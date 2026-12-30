package pluginsdk

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	maxIntVal = int64(^uint(0) >> 1)
	minIntVal = -maxIntVal - 1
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
		return copyRegularFile(path, target, d)
	})
}

func copyRegularFile(src, dst string, d os.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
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

// ConfigInt returns the integer value for key in cfg, or def if missing, non-numeric, or non-integral.
func ConfigInt(cfg map[string]any, key string, def int) int {
	if cfg == nil {
		return def
	}
	if n, ok := parseConfigInt(cfg[key]); ok {
		return n
	}
	return def
}

func parseConfigInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int8:
		return int(v), true
	case int16:
		return int(v), true
	case int32:
		return int(v), true
	case int64:
		if v < minIntVal || v > maxIntVal {
			return 0, false
		}
		return int(v), true
	case uint:
		if uint64(v) > uint64(maxIntVal) {
			return 0, false
		}
		return int(v), true
	case uint8:
		return int(v), true
	case uint16:
		return int(v), true
	case uint32:
		return int(v), true
	case uint64:
		if v > uint64(maxIntVal) {
			return 0, false
		}
		return int(v), true
	case float32:
		return floatToInt(float64(v))
	case float64:
		return floatToInt(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			if n < minIntVal || n > maxIntVal {
				return 0, false
			}
			return int(n), true
		}
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return floatToInt(f)
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || n < minIntVal || n > maxIntVal {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func floatToInt(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	const minFloatInt64 = -9223372036854775808.0
	const maxFloatInt64 = 9223372036854775808.0
	if f < minFloatInt64 || f >= maxFloatInt64 {
		return 0, false
	}
	n := int64(f)
	if n < minIntVal || n > maxIntVal {
		return 0, false
	}
	return int(n), true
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
	if f, ok := toFiniteFloat64(cfg[key]); ok {
		return f
	}
	if s, ok := cfg[key].(string); ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	}
	return def
}

// ApplySchemaDefaults returns a shallow copy of cfg populated with schema property defaults
// for any missing keys.
//
// Deprecated: Use ApplyDefaults.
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
		if err := extractZipEntry(ctx, f, cleanDst, opts, &totalBytes, &fileCount); err != nil {
			return err
		}
	}
	return nil
}

func extractZipEntry(ctx context.Context, f *zip.File, cleanDst string, opts ExtractZipOptions, totalBytes *int64, fileCount *int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.MaxFiles > 0 && *fileCount >= opts.MaxFiles {
		return fmt.Errorf("zip archive exceeds maximum file count (%d)", opts.MaxFiles)
	}
	if f.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlinks in zip archive are not supported: %s", f.Name)
	}
	cleanName, skip, err := validateZipEntryName(f.Name)
	if err != nil {
		return err
	}
	if skip || (opts.Skip != nil && opts.Skip(cleanName)) {
		return nil
	}
	target, err := resolveZipTarget(cleanDst, cleanName, f.Name)
	if err != nil {
		return err
	}

	*fileCount++
	if f.FileInfo().IsDir() {
		return os.MkdirAll(target, 0755)
	}
	return writeZipFile(f, target, opts.MaxTotalBytes, totalBytes)
}

func validateZipEntryName(name string) (string, bool, error) {
	if strings.ContainsAny(name, "\\:") || strings.HasPrefix(name, "/") {
		return "", false, fmt.Errorf("illegal path in zip archive: %s", name)
	}
	if name == "" || name == "." || name == "./" {
		return "", true, nil
	}
	trimmed := strings.TrimSuffix(name, "/")
	cleanName := path.Clean(trimmed)
	if cleanName == "." {
		return "", true, nil
	}
	if !safeRelativePath(cleanName) {
		return "", false, fmt.Errorf("illegal path in zip archive: %s", name)
	}
	return cleanName, false, nil
}

func resolveZipTarget(cleanDst, cleanName, rawName string) (string, error) {
	target := filepath.Join(cleanDst, filepath.FromSlash(cleanName))
	rel, err := filepath.Rel(cleanDst, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("zip path escapes destination directory: %s", rawName)
	}
	return target, nil
}

func writeZipFile(f *zip.File, target string, maxTotalBytes int64, totalBytes *int64) error {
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
		_ = rc.Close()
		return err
	}

	readerLimited, err := limitedZipReader(rc, maxTotalBytes, *totalBytes)
	if err != nil {
		_ = out.Close()
		_ = rc.Close()
		return err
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
	*totalBytes += n
	if maxTotalBytes > 0 && *totalBytes > maxTotalBytes {
		return fmt.Errorf("zip archive exceeds maximum extracted size (%d bytes)", maxTotalBytes)
	}
	return nil
}

func limitedZipReader(rc io.Reader, maxTotalBytes, totalBytes int64) (io.Reader, error) {
	if maxTotalBytes <= 0 {
		return rc, nil
	}
	remaining := maxTotalBytes - totalBytes
	if remaining < 0 {
		return nil, fmt.Errorf("zip archive exceeds maximum extracted size (%d bytes)", maxTotalBytes)
	}
	return io.LimitReader(rc, remaining+1), nil
}
