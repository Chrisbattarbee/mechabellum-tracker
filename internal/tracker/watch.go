package tracker

import (
	"context"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

func (s *Service) Watch(ctx context.Context) error {
	if err := s.Backfill(ctx); err != nil {
		return err
	}
	if err := s.Export(ctx); err != nil {
		return err
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()

	if err := addWatchRecursive(watcher, s.logDir, false); err != nil {
		return err
	}
	if err := addWatchRecursive(watcher, s.replayDir, true); err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-watcher.Errors:
			if err != nil {
				return err
			}
		case event := <-watcher.Events:
			changed, err := s.handleWatchEvent(ctx, watcher, event)
			if err != nil {
				return err
			}
			if changed {
				if err := s.Export(ctx); err != nil {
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
		return true, s.ProcessLogFile(ctx, event.Name)
	}
	if isReplayFile(event.Name) {
		return true, s.ProcessReplayFile(ctx, event.Name)
	}
	return false, nil
}

func addWatchRecursive(watcher *fsnotify.Watcher, root string, recursive bool) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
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
}
