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
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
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
	// AllowCommandConfig keeps CLI configuration files that make a CLI run
	// commands (see commandConfig). Without it they are dropped from the
	// archive, so an import cannot run code in the worker unless
	// ZENITCAST_ALLOW_CUSTOM_COMMANDS is set.
	AllowCommandConfig bool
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
// configuration into the CLI HOME (<dataDir>/cli-home), where the CLIs
// look for it. dir is the preset's credentials.dir (llm.CredentialSpec):
//
//   - dir != "" (e.g. ".claude"): the archive content replaces
//     HOME/<dir>. An archive whose entries all live below <dir> (or below a
//     single top-level directory named like the last element of dir, e.g.
//     "tar czf x.tgz -C ~ .claude") is unwrapped first.
//   - dir == "": the archive is merged into HOME file by file; existing
//     files with the same name are replaced, everything else is kept.
//     Entries below .local/bin (the CLIs' executables) are rejected.
//     Without AllowCommandConfig, so are entries that would replace an
//     existing executable file or symlink (e.g. the Claude binary below
//     ~/.local/share/claude/versions) and entries below a node_modules
//     directory; merged files lose their executable bits.
//
// The archive is extracted into a temporary directory first; only when
// every entry passed the checks is anything changed. Absolute paths, ".."
// components, symlinks, hard links and device files are rejected, as is
// writing through an existing symlink below HOME; files are written with
// mode 0600 (0700 if executable), directories 0700.
func ImportArchive(dataDir, adapter, dir string, data []byte, limits ArchiveLimits) error {
	if adapter == "" || strings.ContainsAny(adapter, `/\:`) || adapter == "." || adapter == ".." || strings.HasPrefix(adapter, ".") {
		return fmt.Errorf("worker: invalid adapter id %q", adapter)
	}
	if err := llm.CheckCredentialDir(dir); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	if dir != "" && reservedTop(dir) {
		return fmt.Errorf("worker: credentials.dir %q is reserved", dir)
	}
	limits = limits.withDefaults()
	home := llm.CLIHomeDir(dataDir)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(home, importPrefix+adapter+"-")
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
	if dir == "" {
		if !limits.AllowCommandConfig {
			if err := dropCommandConfig(tmp, ""); err != nil {
				return err
			}
		}
		return mergeInto(home, tmp, limits.AllowCommandConfig)
	}
	src := unwrap(tmp, dir)
	if !limits.AllowCommandConfig {
		if err := dropCommandConfig(src, dir); err != nil {
			return err
		}
	}
	return replaceDir(home, dir, src, adapter)
}

// commandConfig lists HOME-relative paths of CLI configuration that makes
// a CLI or shell run commands: Claude Code settings (apiKeyHelper, hooks,
// statusLine), its plugins and MCP servers (.claude.json), Gemini/Antigravity
// settings (MCP servers, hooks), shell startup files, git configuration and
// the curl/wget configuration read by the preset install commands
// ("curl ... | sh" with HOME=cli-home). A path ending in "/" covers a
// directory.
var commandConfig = []string{
	".claude/settings.json", ".claude/settings.local.json", ".claude/managed-settings.json", ".claude/plugins/",
	".claude.json", ".gemini/settings.json", ".gemini/antigravity-cli/settings.json",
	".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".profile",
	".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout",
	".gitconfig", ".config/git/", ".npmrc", ".curlrc", ".config/curlrc", ".wgetrc",
}

func normalizeRel(rel string) string {
	parts := strings.Split(strings.ToLower(rel), "/")
	for i, p := range parts {
		parts[i] = strings.TrimRight(p, ". ")
	}
	return strings.Join(parts, "/")
}

// isCommandConfig reports whether the HOME-relative slash path rel is (or
// lies below) an entry of commandConfig.
func isCommandConfig(rel string) bool {
	rel = normalizeRel(rel)
	for _, c := range commandConfig {
		if rel == c || rel+"/" == c || (strings.HasSuffix(c, "/") && strings.HasPrefix(rel, c)) {
			return true
		}
	}
	return false
}

// dropCommandConfig removes every entry below root whose path relative to
// HOME (prefix + relative path below root) is command configuration.
func dropCommandConfig(root, prefix string) error {
	var drop []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		r, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if isCommandConfig(path.Join(prefix, filepath.ToSlash(r))) {
			drop = append(drop, p)
			if d.IsDir() {
				return fs.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range drop {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// Temporary names below HOME used by imports.
const (
	importPrefix = ".import-"
	oldPrefix    = ".old-"
)

// reservedTop reports whether the first element of a slash-separated
// relative path is one of the import's temporary names.
func reservedTop(rel string) bool {
	top, _, _ := strings.Cut(rel, "/")
	return strings.HasPrefix(top, importPrefix) || strings.HasPrefix(top, oldPrefix)
}

// unwrap returns the directory below tmp whose content is the CLI's
// configuration directory dir.
func unwrap(tmp, dir string) string {
	// Whole path present as the only chain of entries: <tmp>/<dir>.
	cur := tmp
	full := true
	for _, part := range strings.Split(dir, "/") {
		if !onlyDir(cur, part) {
			full = false
			break
		}
		cur = filepath.Join(cur, part)
	}
	if full {
		return cur
	}
	if base := path.Base(dir); onlyDir(tmp, base) {
		return filepath.Join(tmp, base)
	}
	return tmp
}

// onlyDir reports whether dir contains exactly one entry, a directory
// called name.
func onlyDir(dir, name string) bool {
	es, err := os.ReadDir(dir)
	return err == nil && len(es) == 1 && es[0].Name() == name && es[0].IsDir()
}

// ensureDirs creates HOME/<rel>'s parent directories (mode 0700) and fails
// if one of them exists but is not a real directory (e.g. a symlink).
func ensureDirs(home, rel string) error {
	cur := home
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		if err := ensureDir(cur, rel); err != nil {
			return err
		}
	}
	return nil
}

func ensureDir(p, rel string) error {
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return os.Mkdir(p, 0o700)
	case err != nil:
		return err
	case !fi.IsDir():
		return unsafeErr("%q: %s exists and is not a directory", rel, p)
	}
	return nil
}

// replaceDir replaces HOME/<dir> with src.
func replaceDir(home, dir, src, adapter string) error {
	if err := ensureDirs(home, dir); err != nil {
		return err
	}
	target := filepath.Join(home, filepath.FromSlash(dir))
	old := ""
	if _, err := os.Lstat(target); err == nil {
		old = filepath.Join(home, oldPrefix+adapter+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err := os.Rename(target, old); err != nil {
			return err
		}
	}
	if err := os.Rename(src, target); err != nil {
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

// mergeInto moves every file below src to the same relative path below
// home, replacing existing files. All entries are checked before anything
// is moved. Unless allowPrograms is set, installed programs (existing
// executable files and symlinks, package code below node_modules) are not
// replaced and merged files are not executable.
func mergeInto(home, src string, allowPrograms bool) error {
	type entry struct {
		rel string
		dir bool
	}
	var entries []entry
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		r, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(r)
		relLower := normalizeRel(rel)
		if reservedTop(relLower) {
			return unsafeErr("entry %q uses a reserved name", rel)
		}
		if relLower == ".local/bin" || strings.HasPrefix(relLower, ".local/bin/") {
			return unsafeErr("entry %q would replace an installed program", rel)
		}
		if !allowPrograms && slices.Contains(strings.Split(relLower, "/"), "node_modules") {
			return unsafeErr("entry %q would replace an installed program", rel)
		}
		entries = append(entries, entry{rel: rel, dir: d.IsDir()})
		dest := filepath.Join(home, r)
		fi, err := os.Lstat(dest)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return err
		case d.IsDir() && !fi.IsDir():
			return unsafeErr("%q exists and is not a directory", rel)
		case !d.IsDir() && fi.IsDir():
			return unsafeErr("%q exists and is a directory", rel)
		case !d.IsDir() && !allowPrograms && (!fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 != 0):
			return unsafeErr("entry %q would replace an installed program", rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// WalkDir visits a directory before its content.
	for _, e := range entries {
		dest := filepath.Join(home, filepath.FromSlash(e.rel))
		if e.dir {
			if err := ensureDir(dest, e.rel); err != nil {
				return err
			}
			continue
		}
		if !allowPrograms {
			if err := os.Chmod(filepath.Join(src, filepath.FromSlash(e.rel)), 0o600); err != nil {
				return err
			}
		}
		// Rename replaces a file or symlink itself; it never follows one.
		if err := os.Rename(filepath.Join(src, filepath.FromSlash(e.rel)), dest); err != nil {
			return err
		}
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
	if strings.ContainsAny(name, "\\:\x00") {
		return "", unsafeErr("invalid entry name %q", name)
	}
	if strings.HasPrefix(name, "/") || filepath.VolumeName(name) != "" {
		return "", unsafeErr("absolute path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", unsafeErr("path traversal in %q", name)
		}
		if part != "." && strings.TrimRight(part, ". ") != part {
			return "", unsafeErr("invalid path component %q in %q", part, name)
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
	// Bound total decompressed bytes read from gzip to prevent bombs made of
	// many tar headers or padding blocks.
	maxTarBytes := x.limits.MaxBytes + int64(x.limits.MaxFiles)*1024 + (1 << 20)
	if maxTarBytes < x.limits.MaxBytes {
		maxTarBytes = math.MaxInt64 - 1
	}
	lr := &io.LimitedReader{R: gz, N: maxTarBytes + 1}
	tr := tar.NewReader(lr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if lr.N == 0 {
				return unsafeErr("decompressed archive exceeds the size limit")
			}
			return nil
		}
		if err != nil {
			if lr.N == 0 {
				return unsafeErr("decompressed archive exceeds the size limit")
			}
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
