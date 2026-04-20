package tracker

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	overlayDefaultPort  = 17373
	overlayRecentLimit  = 3
	overlayWindowTTL    = 90 * time.Second
	overlayWindowMargin = 24
	overlayMaxWidth     = 520
	overlayMaxHeight    = 760
)

//go:embed overlay.html
var overlayHTML string

type overlayManager interface {
	Start(context.Context) error
	Shutdown(context.Context) error
	SetState(OverlayState) error
	Clear() error
}

type BrowserOverlay struct {
	config Config
	logger *FileLogger

	mu           sync.RWMutex
	state        OverlayState
	timer        *time.Timer
	listener     net.Listener
	server       *http.Server
	url          string
	browserPath  string
	browserClass string
	panelAddress string
	started      bool
}

type hyprClient struct {
	Address string `json:"address"`
	Class   string `json:"class"`
	Title   string `json:"title"`
	Monitor int    `json:"monitor"`
}

type hyprMonitor struct {
	ID       int   `json:"id"`
	Width    int   `json:"width"`
	Height   int   `json:"height"`
	X        int   `json:"x"`
	Y        int   `json:"y"`
	Focused  bool  `json:"focused"`
	Reserved []int `json:"reserved"`
}

type overlayBounds struct {
	X      int
	Y      int
	Width  int
	Height int
}

func newOverlayManager(config Config, logger *FileLogger) (overlayManager, error) {
	switch config.OverlayMode {
	case "":
		return nil, nil
	case OverlayModeHyprBrowser:
		return &BrowserOverlay{config: config, logger: logger}, nil
	default:
		return nil, fmt.Errorf("unsupported overlay mode %q", config.OverlayMode)
	}
}

func (o *BrowserOverlay) Start(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()

	if o.started {
		return nil
	}
	if _, err := exec.LookPath("hyprctl"); err != nil {
		return fmt.Errorf("overlay mode %q requires hyprctl in PATH: %w", OverlayModeHyprBrowser, err)
	}

	browserPath, browserClass, err := detectBrowserCommand(o.config.BrowserCommand)
	if err != nil {
		return err
	}

	listener, err := listenOverlay(o.config.OverlayPort)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/overlay", o.handleOverlayPage)
	mux.HandleFunc("/api/overlay/current", o.handleOverlayCurrent)

	server := &http.Server{Handler: mux}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			o.logf("overlay server stopped err=%v", err)
		}
	}()

	o.listener = listener
	o.server = server
	o.url = fmt.Sprintf("http://%s/overlay", listener.Addr().String())
	o.browserPath = browserPath
	o.browserClass = browserClass
	o.started = true
	o.logf("overlay server started url=%q browser=%q class=%q", o.url, o.browserPath, o.browserClass)

	return nil
}

func (o *BrowserOverlay) Shutdown(ctx context.Context) error {
	o.mu.Lock()
	if !o.started {
		o.mu.Unlock()
		return nil
	}
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	address := o.panelAddress
	server := o.server
	listener := o.listener
	o.panelAddress = ""
	o.server = nil
	o.listener = nil
	o.state = OverlayState{}
	o.started = false
	o.mu.Unlock()

	var shutdownErr error
	o.logf("overlay shutdown address=%q", address)
	if address != "" {
		if err := closeOverlayWindow(address); err != nil {
			shutdownErr = err
		}
	}
	if server != nil {
		if err := server.Shutdown(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) && shutdownErr == nil {
			shutdownErr = err
		}
	}
	if listener != nil {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) && shutdownErr == nil {
			shutdownErr = err
		}
	}
	return shutdownErr
}

func (o *BrowserOverlay) SetState(state OverlayState) error {
	o.mu.Lock()
	if !o.started {
		o.mu.Unlock()
		return errors.New("overlay is not started")
	}
	state.Visible = true
	if state.GeneratedAt == 0 {
		state.GeneratedAt = time.Now().Unix()
	}
	o.state = cloneOverlayState(state)
	if o.timer != nil {
		o.timer.Stop()
	}
	o.timer = time.AfterFunc(overlayWindowTTL, func() {
		_ = o.Clear()
	})
	o.mu.Unlock()

	o.logf("overlay set state battle_id=%q mode=%q opponents=%d", state.BattleID, state.Mode, len(state.Opponents))
	return o.ensurePanelWindow()
}

func (o *BrowserOverlay) Clear() error {
	o.mu.Lock()
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	address := o.panelAddress
	o.panelAddress = ""
	o.state = OverlayState{}
	started := o.started
	o.mu.Unlock()

	if !started || address == "" {
		o.logf("overlay clear no-op started=%t address=%q", started, address)
		return nil
	}
	o.logf("overlay clearing window address=%q", address)
	return closeOverlayWindow(address)
}

func (o *BrowserOverlay) currentState() OverlayState {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return cloneOverlayState(o.state)
}

func (o *BrowserOverlay) handleOverlayPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	o.logf("overlay page request remote=%q user_agent=%q", r.RemoteAddr, r.UserAgent())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(overlayHTML))
}

func (o *BrowserOverlay) handleOverlayCurrent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	state := o.currentState()
	o.logf("overlay api request remote=%q visible=%t battle_id=%q opponents=%d", r.RemoteAddr, state.Visible, state.BattleID, len(state.Opponents))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(state)
}

func (o *BrowserOverlay) ensurePanelWindow() error {
	o.mu.RLock()
	address := o.panelAddress
	browserPath := o.browserPath
	browserClass := o.browserClass
	url := o.url
	o.mu.RUnlock()

	clients, err := queryHyprClients()
	if err != nil {
		return err
	}

	if address != "" && findClientByAddress(clients, address) == nil {
		o.logf("overlay address %q no longer present", address)
		address = ""
	}
	if address == "" {
		if client := findOverlayWindow(clients, browserClass); client != nil {
			o.logf("closing unmanaged overlay window address=%q class=%q before relaunch", client.Address, client.Class)
			if err := closeOverlayWindow(client.Address); err != nil {
				return err
			}
		}
	}
	if address == "" {
		o.logf("launching overlay browser browser=%q url=%q", browserPath, url)
		if err := launchBrowserOverlay(browserPath, url); err != nil {
			return err
		}
		address, err = waitForOverlayWindow(browserClass, 10*time.Second)
		if err != nil {
			return err
		}
		o.logf("overlay browser window appeared address=%q", address)
	}

	gameAddress, bounds, err := resolveOverlayLayout(clients, address)
	if err != nil {
		return err
	}
	o.logf("applying overlay layout address=%q game_address=%q x=%d y=%d width=%d height=%d", address, gameAddress, bounds.X, bounds.Y, bounds.Width, bounds.Height)
	if err := applyOverlayLayout(address, bounds, gameAddress); err != nil {
		return err
	}

	o.mu.Lock()
	if o.started {
		o.panelAddress = address
	}
	o.mu.Unlock()

	return nil
}

func detectBrowserCommand(configured string) (string, string, error) {
	if configured != "" {
		path, err := exec.LookPath(configured)
		if err != nil {
			return "", "", fmt.Errorf("overlay browser %q not found: %w", configured, err)
		}
		return path, browserClassForCommand(path), nil
	}

	for _, candidate := range []string{"brave", "google-chrome"} {
		path, err := exec.LookPath(candidate)
		if err == nil {
			return path, browserClassForCommand(path), nil
		}
	}

	return "", "", errors.New("overlay requires brave or google-chrome in PATH")
}

func browserClassForCommand(command string) string {
	base := strings.ToLower(filepath.Base(command))
	switch {
	case strings.Contains(base, "brave"):
		return "brave"
	case strings.Contains(base, "chrome"):
		return "chrome"
	default:
		return base
	}
}

func listenOverlay(port int) (net.Listener, error) {
	if port <= 0 {
		port = overlayDefaultPort
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err == nil {
		return listener, nil
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

func launchBrowserOverlay(browserPath, url string) error {
	cmd := exec.Command(browserPath, "--new-window", "--app="+url)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch overlay browser: %w", err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func queryHyprClients() ([]hyprClient, error) {
	output, err := commandOutput("hyprctl", "clients", "-j")
	if err != nil {
		return nil, err
	}
	var clients []hyprClient
	if err := json.Unmarshal(output, &clients); err != nil {
		return nil, err
	}
	return clients, nil
}

func queryHyprMonitors() ([]hyprMonitor, error) {
	output, err := commandOutput("hyprctl", "monitors", "-j")
	if err != nil {
		return nil, err
	}
	var monitors []hyprMonitor
	if err := json.Unmarshal(output, &monitors); err != nil {
		return nil, err
	}
	return monitors, nil
}

func waitForOverlayWindow(browserClass string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		clients, err := queryHyprClients()
		if err == nil {
			if client := findOverlayWindow(clients, browserClass); client != nil {
				return client.Address, nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", fmt.Errorf("overlay window %q did not appear", OverlayTitle)
}

func findOverlayWindow(clients []hyprClient, browserClass string) *hyprClient {
	for i := range clients {
		if clients[i].Title == OverlayTitle && overlayClassMatchesBrowser(clients[i].Class, browserClass) {
			return &clients[i]
		}
	}
	return nil
}

func findClientByAddress(clients []hyprClient, address string) *hyprClient {
	for i := range clients {
		if clients[i].Address == address {
			return &clients[i]
		}
	}
	return nil
}

func findMechabellumClient(clients []hyprClient) *hyprClient {
	for i := range clients {
		if clients[i].Title == "Mechabellum" {
			return &clients[i]
		}
	}
	for i := range clients {
		if strings.Contains(clients[i].Title, "Mechabellum") {
			return &clients[i]
		}
	}
	return nil
}

func resolveOverlayLayout(clients []hyprClient, overlayAddress string) (string, overlayBounds, error) {
	monitors, err := queryHyprMonitors()
	if err != nil {
		return "", overlayBounds{}, err
	}
	if len(monitors) == 0 {
		return "", overlayBounds{}, errors.New("hyprctl returned no monitors")
	}

	var (
		targetMonitor *hyprMonitor
		gameAddress   string
	)
	if gameClient := findMechabellumClient(clients); gameClient != nil {
		gameAddress = gameClient.Address
		for i := range monitors {
			if monitors[i].ID == gameClient.Monitor {
				targetMonitor = &monitors[i]
				break
			}
		}
	}
	if targetMonitor == nil {
		for i := range monitors {
			if monitors[i].Focused {
				targetMonitor = &monitors[i]
				break
			}
		}
	}
	if targetMonitor == nil {
		targetMonitor = &monitors[0]
	}

	return gameAddress, boundsForMonitor(*targetMonitor), nil
}

func boundsForMonitor(monitor hyprMonitor) overlayBounds {
	availableWidth := monitor.Width
	availableHeight := monitor.Height
	marginTop := overlayWindowMargin
	marginLeft := overlayWindowMargin
	marginRight := overlayWindowMargin

	if len(monitor.Reserved) == 4 {
		availableWidth -= monitor.Reserved[0] + monitor.Reserved[2]
		availableHeight -= monitor.Reserved[1] + monitor.Reserved[3]
		marginLeft += monitor.Reserved[0]
		marginTop += monitor.Reserved[1]
		marginRight += monitor.Reserved[2]
	}
	if availableWidth < overlayWindowMargin*2 {
		availableWidth = monitor.Width
	}
	if availableHeight < overlayWindowMargin*2 {
		availableHeight = monitor.Height
	}

	width := min(overlayMaxWidth, availableWidth*28/100)
	height := min(overlayMaxHeight, availableHeight*70/100)
	if width < 320 {
		width = min(320, availableWidth)
	}
	if height < 360 {
		height = min(360, availableHeight)
	}

	return overlayBounds{
		X:      monitor.X + monitor.Width - width - marginRight,
		Y:      monitor.Y + marginTop,
		Width:  width,
		Height: height,
	}
}

func applyOverlayLayout(address string, bounds overlayBounds, gameAddress string) error {
	return runCommand("hyprctl", "--batch", strings.Join(overlayBatchCommands(address, bounds, gameAddress), "; "))
}

func closeOverlayWindow(address string) error {
	clients, err := queryHyprClients()
	if err != nil {
		return err
	}
	if findClientByAddress(clients, address) == nil {
		return nil
	}
	return runCommand("hyprctl", "dispatch", "closewindow", "address:"+address)
}

func commandOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

func runCommand(name string, args ...string) error {
	_, err := commandOutput(name, args...)
	return err
}

func cloneOverlayState(state OverlayState) OverlayState {
	clone := state
	clone.Opponents = slices.Clone(state.Opponents)
	for i := range clone.Opponents {
		clone.Opponents[i].Recent = slices.Clone(state.Opponents[i].Recent)
	}
	return clone
}

func overlayClassMatchesBrowser(className, browserClass string) bool {
	if browserClass == "" {
		return true
	}
	left := strings.ToLower(strings.TrimSpace(className))
	right := strings.ToLower(strings.TrimSpace(browserClass))
	return left == right || strings.Contains(left, right)
}

func overlayBatchCommands(address string, bounds overlayBounds, gameAddress string) []string {
	commands := []string{
		fmt.Sprintf("dispatch setfloating address:%s", address),
		fmt.Sprintf("dispatch pin address:%s", address),
		fmt.Sprintf("dispatch resizewindowpixel exact %d %d,address:%s", bounds.Width, bounds.Height, address),
		fmt.Sprintf("dispatch movewindowpixel exact %d %d,address:%s", bounds.X, bounds.Y, address),
	}
	if gameAddress != "" {
		commands = append(commands, fmt.Sprintf("dispatch focuswindow address:%s", gameAddress))
	}
	return commands
}

func (o *BrowserOverlay) logf(format string, args ...any) {
	if o == nil || o.logger == nil {
		return
	}
	o.logger.Printf(format, args...)
}
