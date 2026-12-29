package pluginsdk

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// ReportServerProgress forwards a progress update for the active operation when an OperationID is present.
func ReportServerProgress(ctx context.Context, c ServerContext, percent float64, message string) {
	if c.OperationID != "" {
		_ = ReportProgress(ctx, Progress{OperationID: c.OperationID, Percent: percent, Message: message})
	}
}

// EntryPoint returns the platform-specific executable filename for a game plugin binary.
func EntryPoint(baseName string) string {
	if runtime.GOOS == "windows" {
		return baseName + ".exe"
	}
	return baseName
}

// PrepareRestore validates the common restore preconditions (the server must be stopped)
// before invoking the adapter-specific restore preparation logic.
func PrepareRestore(r RestoreContext, fn func(RestoreContext) (ProvisionResult, error)) (ProvisionResult, error) {
	if r.Status != "STOPPED" {
		return ProvisionResult{}, errors.New("server must be stopped to prepare restore")
	}
	return fn(r)
}

// CopyDirOptions configures CopyDir behavior.
type CopyDirOptions struct {
	// Skip optionally filters entries by their slash-normalized relative path.
	// Returning true skips a file or the entire subtree for a directory.
	Skip func(rel string, d os.DirEntry) bool
	// SymlinkErr is returned when a symlink is encountered. If nil, a default error is returned.
	SymlinkErr error
	// EnsureParentDir creates parent directories before writing files (useful when merging into a target tree).
	EnsureParentDir bool
}

// CopyDir recursively copies files and directories from src into dst, rejecting symlinks
// and honoring context cancellation.
func CopyDir(ctx context.Context, src, dst string, opts CopyDirOptions) error {
	symlinkErr := opts.SymlinkErr
	if symlinkErr == nil {
		symlinkErr = errors.New("symlinks are not supported")
	}
	return filepath.WalkDir(src, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		rel, e := filepath.Rel(src, path)
		if e != nil || rel == "." {
			return e
		}
		if opts.Skip != nil && opts.Skip(filepath.ToSlash(rel), d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return symlinkErr
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if opts.EnsureParentDir {
			if e = os.MkdirAll(filepath.Dir(target), 0700); e != nil {
				return e
			}
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		in, e := os.Open(path)
		if e != nil {
			return e
		}
		defer in.Close()
		out, e := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if e != nil {
			return e
		}
		_, e = io.Copy(out, in)
		closeErr := out.Close()
		if e != nil {
			return e
		}
		return closeErr
	})
}

// HasAllConsents reports whether receipts satisfy every required consent with
// matching ID and Version plus non-empty UserID and AcceptedAt.
func HasAllConsents(receipts []ConsentReceipt, requirements []ConsentRequirement) bool {
	for _, req := range requirements {
		found := false
		for _, r := range receipts {
			if r.ID == req.ID && r.Version == req.Version && r.UserID != "" && r.AcceptedAt != "" {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// ConfigString returns the non-empty string value for key in cfg, or def if missing/empty/wrong type.
func ConfigString(cfg map[string]any, key, def string) string {
	if cfg == nil {
		return def
	}
	if v, ok := cfg[key].(string); ok && v != "" {
		return v
	}
	return def
}

// ConfigInt returns the integer value for key in cfg, or def if missing or non-numeric.
func ConfigInt(cfg map[string]any, key string, def int) int {
	if cfg == nil {
		return def
	}
	switch v := cfg[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

// ConfigBool returns the boolean value for key in cfg, or def if missing or non-boolean.
func ConfigBool(cfg map[string]any, key string, def bool) bool {
	if cfg == nil {
		return def
	}
	switch v := cfg[key].(type) {
	case bool:
		return v
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b
		}
	}
	return def
}

// ConfigFloat returns the float64 value for key in cfg, or def if missing or non-numeric.
func ConfigFloat(cfg map[string]any, key string, def float64) float64 {
	if cfg == nil {
		return def
	}
	switch v := cfg[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f
		}
	}
	return def
}

// ApplySchemaDefaults returns a shallow copy of cfg populated with schema property defaults
// for any missing keys.
func ApplySchemaDefaults(schema Schema, cfg map[string]any) map[string]any {
	out := make(map[string]any, len(schema.Properties))
	for k, prop := range schema.Properties {
		if prop.Default != nil {
			out[k] = prop.Default
		}
	}
	maps.Copy(out, cfg)
	return out
}

// SwapDirectory atomically replaces targetDir with stagedDir using a sibling rollback directory.
// If replacing fails, it attempts to restore the original directory before returning an error.
func SwapDirectory(targetDir, stagedDir string) error {
	rollback := stagedDir + "-previous"
	if err := os.Rename(targetDir, rollback); err != nil {
		return err
	}
	if err := os.Rename(stagedDir, targetDir); err != nil {
		if restore := os.Rename(rollback, targetDir); restore != nil {
			return fmt.Errorf("replacement failed: %v; rollback failed: %w", err, restore)
		}
		return err
	}
	if err := os.RemoveAll(rollback); err != nil {
		return fmt.Errorf("updated but previous directory cleanup failed: %w", err)
	}
	return nil
}

// ExtractZipOptions configures ExtractZip safety limits and filtering.
type ExtractZipOptions struct {
	// MaxTotalBytes limits the total decompressed bytes written. 0 disables the limit.
	MaxTotalBytes int64
	// MaxFiles limits the number of archive entries extracted. 0 disables the limit.
	MaxFiles int
	// Skip optionally filters entries by their slash-normalized name.
	Skip func(name string) bool
}

// ExtractZip safely extracts a zip archive into dstDir, rejecting path traversal (ZipSlip),
// symlinks, and honoring size/file limits and context cancellation.
func ExtractZip(ctx context.Context, srcPath, dstDir string, opts ExtractZipOptions) error {
	reader, err := zip.OpenReader(srcPath)
	if err != nil {
		return err
	}
	defer reader.Close()

	cleanDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cleanDst, 0755); err != nil {
		return err
	}

	var totalBytes int64
	var fileCount int

	for _, f := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if opts.MaxFiles > 0 && fileCount >= opts.MaxFiles {
			return fmt.Errorf("zip archive exceeds maximum file count (%d)", opts.MaxFiles)
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks in zip archive are not supported: %s", f.Name)
		}
		cleanName := filepath.ToSlash(filepath.Clean(f.Name))
		if cleanName == "." || cleanName == "" {
			continue
		}
		if strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "../") || cleanName == ".." {
			return fmt.Errorf("illegal path in zip archive: %s", f.Name)
		}
		if opts.Skip != nil && opts.Skip(cleanName) {
			continue
		}

		target := filepath.Join(cleanDst, filepath.FromSlash(cleanName))
		rel, err := filepath.Rel(cleanDst, target)
		if err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("zip path escapes destination directory: %s", f.Name)
		}

		fileCount++
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return err
		}

		var readerLimited io.Reader = rc
		if opts.MaxTotalBytes > 0 {
			remaining := opts.MaxTotalBytes - totalBytes
			if remaining < 0 {
				out.Close()
				rc.Close()
				return fmt.Errorf("zip archive exceeds maximum extracted size (%d bytes)", opts.MaxTotalBytes)
			}
			readerLimited = io.LimitReader(rc, remaining+1)
		}
		n, copyErr := io.Copy(out, readerLimited)
		closeOutErr := out.Close()
		closeInErr := rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		if closeInErr != nil {
			return closeInErr
		}
		totalBytes += n
		if opts.MaxTotalBytes > 0 && totalBytes > opts.MaxTotalBytes {
			return fmt.Errorf("zip archive exceeds maximum extracted size (%d bytes)", opts.MaxTotalBytes)
		}
	}
	return nil
}
