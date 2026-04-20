package tracker

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

func (s *Service) Watch(ctx context.Context) error {
	s.logf("watch started")
	if err := s.Backfill(ctx); err != nil {
		s.logf("watch backfill failed err=%v", err)
		return err
	}
	if err := s.Export(ctx); err != nil {
		s.logf("initial export failed err=%v", err)
		return err
	}
	if s.overlay != nil {
		if err := s.overlay.Start(ctx); err != nil {
			s.logf("overlay start failed err=%v", err)
			return err
		}
	}
	s.liveOverlayOn = true
	s.logf("live overlay enabled=%t", s.overlay != nil)
	if err := s.resumeLiveOverlay(ctx); err != nil {
		s.logf("live overlay resume failed err=%v", err)
		return err
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()

	for _, root := range s.logRoots() {
		s.logf("watching log root path=%q", root)
		if err := addWatchRecursive(watcher, root, false); err != nil {
			return err
		}
	}
	s.logf("watching replay root path=%q", s.replayDir)
	if err := addWatchRecursive(watcher, s.replayDir, true); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			s.logf("watch context cancelled")
			return nil
		case err := <-watcher.Errors:
			if err != nil {
				s.logf("watcher error err=%v", err)
				return err
			}
		case event := <-watcher.Events:
			s.logf("watcher event path=%q op=%s", event.Name, event.Op.String())
			changed, err := s.handleWatchEvent(ctx, watcher, event)
			if err != nil {
				s.logf("handle watch event failed path=%q err=%v", event.Name, err)
				return err
			}
			if changed {
				if err := s.Export(ctx); err != nil {
					s.logf("export after change failed path=%q err=%v", event.Name, err)
					return err
				}
			}
		}
	}
}

func (s *Service) handleWatchEvent(ctx context.Context, watcher *fsnotify.Watcher, event fsnotify.Event) (bool, error) {
	if event.Name == "" {
		return false, nil
	}

	if event.Op&fsnotify.Create != 0 {
		info, err := os.Stat(event.Name)
		if err == nil && info.IsDir() {
			if err := addWatchRecursive(watcher, event.Name, true); err != nil {
				return false, err
			}
			return false, nil
		}
	}

	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 {
		return false, nil
	}

	if isLogFile(event.Name) {
		s.logf("processing watched log path=%q", event.Name)
		err := s.ProcessLogFile(ctx, event.Name)
		if os.IsNotExist(err) {
			s.logf("watched log disappeared before processing path=%q", event.Name)
			return false, nil
		}
		return true, err
	}
	if isReplayFile(event.Name) {
		s.logf("processing watched replay path=%q", event.Name)
		err := s.ProcessReplayFile(ctx, event.Name)
		if os.IsNotExist(err) {
			s.logf("watched replay disappeared before processing path=%q", event.Name)
			return false, nil
		}
		return true, err
	}
	return false, nil
}

func addWatchRecursive(watcher *fsnotify.Watcher, root string, recursive bool) error {
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		if path != root && !recursive {
			return filepath.SkipDir
		}
		return watcher.Add(path)
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
