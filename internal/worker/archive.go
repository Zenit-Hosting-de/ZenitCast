package worker

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// ArchiveLimits bound a credential archive import.
type ArchiveLimits struct {
	MaxBytes     int64 // total uncompressed size (default 64 MiB)
	MaxFiles     int   // number of entries (default 10000)
	MaxFileBytes int64 // single file size (default MaxBytes)
}

func (l ArchiveLimits) withDefaults() ArchiveLimits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = 64 << 20
	}
	if l.MaxFiles <= 0 {
		l.MaxFiles = 10000
	}
	if l.MaxFileBytes <= 0 || l.MaxFileBytes > l.MaxBytes {
		l.MaxFileBytes = l.MaxBytes
	}
	return l
}

// ErrUnsafeArchive is returned for archives with path traversal, links,
// special files or excessive size.
var ErrUnsafeArchive = errors.New("worker: unsafe credential archive")

// ImportArchive extracts a tar.gz or zip archive with a CLI's
// configuration directory into <dataDir>/cli-home/<adapter>. The archive is
// extracted into a temporary directory first; only when every entry passed
// the checks does it replace the previous directory. Absolute paths, ".."
// components, symlinks, hard links and device files are rejected; files
// are written with mode 0600 (0700 if executable), directories 0700.
func ImportArchive(dataDir, adapter string, data []byte, limits ArchiveLimits) error {
	if adapter == "" || strings.ContainsAny(adapter, `/\:`) || adapter == "." || adapter == ".." || strings.HasPrefix(adapter, ".") {
		return fmt.Errorf("worker: invalid adapter id %q", adapter)
	}
	limits = limits.withDefaults()
	home := llm.CLIHomeDir(dataDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(home, ".import-"+adapter+"-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	x := &extractor{root: tmp, limits: limits}
	switch {
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		err = x.tarGz(data)
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("PK\x05\x06")):
		err = x.zip(data)
	default:
		err = errors.New("worker: archive must be .tar.gz or .zip")
	}
	if err != nil {
		return err
	}

	target := filepath.Join(home, adapter)
	old := ""
	if _, err := os.Lstat(target); err == nil {
		old = filepath.Join(home, ".old-"+adapter+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err := os.Rename(target, old); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		if old != "" {
			_ = os.Rename(old, target)
		}
		return err
	}
	if err := os.Chmod(target, 0o700); err != nil {
		return err
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}
	return nil
}

type extractor struct {
	root   string
	limits ArchiveLimits
	files  int
	total  int64
}

func unsafeErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafeArchive, fmt.Sprintf(format, args...))
}

// cleanName validates an entry name and returns it as a relative,
// slash-separated path ("" for the root itself).
func cleanName(name string) (string, error) {
	if strings.ContainsRune(name, 0) || strings.Contains(name, `\`) {
		return "", unsafeErr("invalid entry name %q", name)
	}
	if strings.HasPrefix(name, "/") || filepath.VolumeName(name) != "" {
		return "", unsafeErr("absolute path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", unsafeErr("path traversal in %q", name)
		}
	}
	c := path.Clean(name)
	if c == "." {
		return "", nil
	}
	if strings.HasPrefix(c, "../") || c == ".." {
		return "", unsafeErr("path traversal in %q", name)
	}
	return c, nil
}

func (x *extractor) count() error {
	x.files++
	if x.files > x.limits.MaxFiles {
		return unsafeErr("more than %d entries", x.limits.MaxFiles)
	}
	return nil
}

func (x *extractor) dest(rel string) (string, error) {
	p := filepath.Join(x.root, filepath.FromSlash(rel))
	r, err := filepath.Rel(x.root, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", unsafeErr("path escapes target: %q", rel)
	}
	return p, nil
}

func (x *extractor) mkdir(rel string) error {
	if rel == "" {
		return nil
	}
	p, err := x.dest(rel)
	if err != nil {
		return err
	}
	return os.MkdirAll(p, 0o700)
}

func (x *extractor) file(rel string, mode fs.FileMode, r io.Reader) error {
	if rel == "" {
		return unsafeErr("file entry without name")
	}
	p, err := x.dest(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	perm := fs.FileMode(0o600)
	if mode&0o100 != 0 {
		perm = 0o700
	}
	// O_EXCL: a duplicate entry must not overwrite (or follow) anything.
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return unsafeErr("cannot create %q: %v", rel, err)
	}
	limit := min(x.limits.MaxFileBytes, x.limits.MaxBytes-x.total)
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	cerr := f.Close()
	x.total += n
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if n > limit {
		return unsafeErr("archive content exceeds the size limit")
	}
	return nil
}

func (x *extractor) tarGz(data []byte) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("worker: gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("worker: tar: %w", err)
		}
		if err := x.count(); err != nil {
			return err
		}
		rel, err := cleanName(h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = x.mkdir(rel)
		case tar.TypeReg: // the reader maps the legacy TypeRegA to TypeReg
			err = x.file(rel, fs.FileMode(h.Mode), tr)
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		default:
			err = unsafeErr("entry %q has unsupported type %q (links and special files are not allowed)", h.Name, string(h.Typeflag))
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) zip(data []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("worker: zip: %w", err)
	}
	for _, f := range zr.File {
		if err := x.count(); err != nil {
			return err
		}
		rel, err := cleanName(f.Name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			err = x.mkdir(rel)
		case mode.IsRegular():
			var rc io.ReadCloser
			rc, err = f.Open()
			if err == nil {
				err = x.file(rel, mode, rc)
				rc.Close()
			}
		default:
			err = unsafeErr("entry %q is not a regular file or directory", f.Name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
