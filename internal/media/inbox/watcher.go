package inbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// ScanSummary summarizes one watch-folder scan pass.
type ScanSummary struct {
	WatchDir   string `json:"watchDir"`
	Ingested   int    `json:"ingested"`
	Duplicates int    `json:"duplicates"`
	Rejected   int    `json:"rejected"`
	Skipped    int    `json:"skipped"`
}

// Run polls WatchDir until ctx is canceled. When WatchDir is empty, Run returns
// immediately without error.
func (s *Service) Run(ctx context.Context) error {
	if s.watchDir == "" {
		return nil
	}
	if err := s.ensureWatchDirs(); err != nil {
		return fmt.Errorf("inbox: prepare watch dir %q: %w", s.watchDir, err)
	}
	s.log.Info("media inbox watch folder active", "dir", s.watchDir, "poll_interval", s.pollInterval)

	// Immediate initial scan on startup.
	if _, err := s.ScanOnce(ctx); err != nil && ctx.Err() == nil {
		s.log.Warn("initial media inbox scan failed", "err", err)
	}

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if _, err := s.ScanOnce(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("media inbox scan failed", "err", err)
			}
		}
	}
}

// ScanOnce inspects WatchDir once, ingesting settled media files and moving
// them to processed/ or rejected/. Concurrent calls (e.g. background loop and
// manual HTTP trigger) are serialized.
func (s *Service) ScanOnce(ctx context.Context) (*ScanSummary, error) {
	if s.watchDir == "" {
		return nil, ErrWatchDirUnconfigured
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err := s.ensureWatchDirs(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.watchDir)
	if err != nil {
		return nil, fmt.Errorf("inbox: read watch dir: %w", err)
	}
	sum := &ScanSummary{WatchDir: s.watchDir}
	now := s.now()
	for _, entry := range entries {
		if ctx.Err() != nil {
			return sum, ctx.Err()
		}
		name := entry.Name()
		if shouldSkipEntry(name) {
			sum.Skipped++
			continue
		}
		fullPath := filepath.Join(s.watchDir, name)
		linfo, err := os.Lstat(fullPath)
		if err != nil {
			sum.Skipped++
			continue
		}
		// Never follow symlinks or descend into subdirectories (processed/, rejected/).
		if linfo.IsDir() || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			sum.Skipped++
			continue
		}
		// Wait until the file has stopped changing (e.g. active browser download).
		if s.settleDelay > 0 && now.Sub(linfo.ModTime()) < s.settleDelay {
			sum.Skipped++
			continue
		}

		f, err := os.Open(fullPath)
		if err != nil {
			s.log.Warn("watch folder open failed", "file", name, "err", err)
			sum.Skipped++
			continue
		}
		finfo, statErr := f.Stat()
		if statErr != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
			_ = f.Close()
			s.log.Warn("watch folder entry changed before open; skipping", "file", name)
			sum.Skipped++
			continue
		}
		item, ingestErr := s.Ingest(ctx, IngestRequest{
			Reader:       f,
			OriginalName: name,
			Source:       domain.MediaSourceWatchFolder,
			Options:      s.watchDefs,
			Actor:        ActorMediaInbox,
		})
		_ = f.Close()

		switch {
		case ingestErr == nil:
			sum.Ingested++
			s.log.Info("ingested media from watch folder", "file", name, "id", item.ID, "mime", item.MimeType, "status", item.Status)
			s.moveWatchFile(fullPath, filepath.Join(s.watchDir, "processed"), name)
		case errors.Is(ingestErr, ErrDuplicate):
			sum.Duplicates++
			s.log.Info("duplicate media in watch folder skipped", "file", name)
			s.moveWatchFile(fullPath, filepath.Join(s.watchDir, "processed"), name)
		case errors.Is(ingestErr, ErrUnsupportedMedia), errors.Is(ingestErr, ErrEmptyFile), errors.Is(ingestErr, ErrFileTooLarge), errors.Is(ingestErr, ErrInvalidInput):
			sum.Rejected++
			s.log.Warn("rejected invalid file in watch folder", "file", name, "err", ingestErr)
			s.moveWatchFile(fullPath, filepath.Join(s.watchDir, "rejected"), name)
		default:
			// Transient error (e.g. DB down): keep the file for the next scan.
			s.log.Warn("watch folder ingest error (will retry)", "file", name, "err", ingestErr)
			sum.Skipped++
		}
	}
	return sum, nil
}

func (s *Service) ensureWatchDirs() error {
	for _, sub := range []string{
		s.watchDir,
		filepath.Join(s.watchDir, "processed"),
		filepath.Join(s.watchDir, "rejected"),
	} {
		if err := os.MkdirAll(sub, 0o750); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) moveWatchFile(srcPath, destDir, name string) {
	baseName := filepath.Base(name)
	dst := filepath.Join(destDir, baseName)
	if _, err := os.Stat(dst); err == nil {
		ext := filepath.Ext(baseName)
		stem := strings.TrimSuffix(baseName, ext)
		dst = filepath.Join(destDir, fmt.Sprintf("%s_%s%s", stem, uuid.NewString()[:8], ext))
	}
	if err := os.Rename(srcPath, dst); err != nil {
		s.log.Warn("failed to move watch folder file", "src", srcPath, "dst", dst, "err", err)
	}
}

func shouldSkipEntry(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || name == "processed" || name == "rejected" {
		return true
	}
	lower := strings.ToLower(name)
	for _, suf := range []string{".tmp", ".part", ".crdownload", ".download", ".partial"} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return false
}
