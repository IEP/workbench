package duck

import (
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"

	"github.com/IEP/workbench/internal/apperr"
)

// bundled holds the extensions remote imports load, gzipped as <platform>/<name>.duckdb_extension.gz, with
// platform DuckDB's name for it (osx_arm64, linux_amd64, ...). `make extensions` and the Dockerfile put them
// there before the Go build; until then it holds only a placeholder, and remote imports say so.
//
//go:embed all:extensions
var bundled embed.FS

// duckdbPlatform is DuckDB's name for the platform this binary runs on.
func duckdbPlatform() string {
	goos := runtime.GOOS
	if goos == "darwin" {
		goos = "osx"
	}
	return goos + "_" + runtime.GOARCH
}

// extensionPath is the file to LOAD for the named extension: from the configured extension directory, else
// the built-in copy, unpacked on first use.
func (e *Engine) extensionPath(name string) (string, error) {
	if e.cfg.ExtensionDir != "" {
		dir, err := filepath.Abs(e.cfg.ExtensionDir)
		if err != nil {
			return "", err
		}
		p := filepath.Join(dir, name+".duckdb_extension")
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			return "", apperr.Unavailable("This server can't read this kind of source: the %s extension isn't installed (looked in %s)", name, dir)
		}
		return p, nil
	}

	e.extMu.Lock()
	defer e.extMu.Unlock()
	if p, ok := e.extPaths[name]; ok {
		return p, nil
	}
	p, err := e.unpack(name)
	if err != nil {
		return "", err
	}
	e.extPaths[name] = p
	return p, nil
}

// unpack writes the built-in copy of the named extension, unchanged (DuckDB still checks its signature on
// LOAD), to <data dir>/extensions/<name>/<hash of the embedded file>/<name>.duckdb_extension: a new build never
// loads an older build's copy, and removes it. The file keeps its name: DuckDB finds the extension's entry
// point from it.
func (e *Engine) unpack(name string) (string, error) {
	src := path.Join("extensions", duckdbPlatform(), name+".duckdb_extension.gz")
	sum, err := hashEmbedded(src)
	if errors.Is(err, fs.ErrNotExist) {
		return "", apperr.Unavailable("This server can't read this kind of source: the %s extension isn't included in this build", name)
	}
	if err != nil {
		return "", fmt.Errorf("read the built-in %s extension: %w", name, err)
	}
	versions := filepath.Join(e.extRoot, name)
	target := filepath.Join(versions, sum, name+".duckdb_extension")
	if _, err := os.Stat(target); err == nil {
		return target, nil
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return "", fmt.Errorf("unpack the %s extension: %w", name, err)
	}
	if err := gunzipTo(src, target); err != nil {
		return "", fmt.Errorf("unpack the %s extension: %w", name, err)
	}
	// Copies earlier builds unpacked.
	if old, err := os.ReadDir(versions); err == nil {
		for _, d := range old {
			if d.Name() != sum {
				_ = os.RemoveAll(filepath.Join(versions, d.Name()))
			}
		}
	}
	return target, nil
}

func hashEmbedded(src string) (string, error) {
	f, err := bundled.Open(src)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// maxExtensionBytes bounds an unpacked extension (the biggest is about 60 MB).
const maxExtensionBytes = 512 << 20

// gunzipTo writes the embedded gzip file src, decompressed, to target, through a temporary file renamed
// into place: target is never seen half written.
func gunzipTo(src, target string) (err error) {
	f, err := bundled.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()

	tmp, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	n, err := io.Copy(tmp, io.LimitReader(zr, maxExtensionBytes+1))
	if err != nil {
		return err
	}
	if n > maxExtensionBytes {
		return fmt.Errorf("bigger than %d bytes unpacked", maxExtensionBytes)
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}
