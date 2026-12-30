package pluginsdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CLIOptions configures the standard plugin CLI entrypoint (--manifest, --write-assets,
// --write-ui, and JSON-RPC stdio serving).
type CLIOptions struct {
	Manifest    func() Manifest
	Handle      Handler
	WriteAssets func(dir string) error
	WriteUI     func(dir string) error
	// UIFiles is a convenience map of relative filename -> contents written by --write-ui
	// when WriteUI is nil.
	UIFiles map[string][]byte
}

// RunCLI executes the standard plugin CLI lifecycle and exits with status 1 on error.
// When serving RPC, it redirects os.Stdout to os.Stderr so third-party library logs
// cannot corrupt the JSON-RPC protocol stream.
func RunCLI(opts CLIOptions) {
	protocol := os.Stdout
	if len(os.Args) == 1 {
		os.Stdout = os.Stderr
	}
	if err := RunCLIWithIO(context.Background(), os.Args[1:], os.Stdin, protocol, opts); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// RunCLIWithIO executes the plugin CLI flags or RPC server using explicit streams.
func RunCLIWithIO(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, opts CLIOptions) error {
	if len(args) == 0 {
		if opts.Handle == nil {
			return errors.New("plugin RPC handler is nil")
		}
		return Serve(ctx, stdin, stdout, opts.Handle)
	}

	switch args[0] {
	case "--write-assets":
		return runWriteAssets(args[1:], opts)
	case "--write-ui":
		return runWriteUI(args[1:], opts)
	case "--manifest":
		return runManifest(args[1:], stdout, opts)
	default:
		return fmt.Errorf("unexpected CLI arguments: %v", args)
	}
}

func runWriteAssets(args []string, opts CLIOptions) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("--write-assets requires exactly one target directory")
	}
	if opts.WriteAssets == nil {
		return errors.New("plugin does not provide assets")
	}
	return opts.WriteAssets(args[0])
}

func runWriteUI(args []string, opts CLIOptions) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("--write-ui requires exactly one target directory")
	}
	if opts.WriteUI != nil {
		return opts.WriteUI(args[0])
	}
	if len(opts.UIFiles) == 0 {
		return errors.New("plugin does not provide UI files")
	}
	return writeUIFiles(args[0], opts.UIFiles)
}

func runManifest(args []string, stdout io.Writer, opts CLIOptions) error {
	if len(args) != 0 {
		return errors.New("--manifest does not accept arguments")
	}
	if opts.Manifest == nil {
		return errors.New("plugin manifest callback is nil")
	}
	return json.NewEncoder(stdout).Encode(opts.Manifest())
}

func writeUIFiles(dir string, files map[string][]byte) error {
	cleanDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cleanDir, 0755); err != nil {
		return err
	}
	for name, content := range files {
		target, err := resolveRelativeOutputPath(cleanDir, name)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, content, 0644); err != nil {
			return err
		}
	}
	return nil
}

func resolveRelativeOutputPath(cleanDir, name string) (string, error) {
	if !safeRelativePath(name) || filepath.IsAbs(name) {
		return "", fmt.Errorf("unsafe UI file path: %s", name)
	}
	target := filepath.Join(cleanDir, filepath.FromSlash(name))
	rel, err := filepath.Rel(cleanDir, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("UI file path escapes target directory: %s", name)
	}
	return target, nil
}

// WriteEmbeddedFS writes all regular files from fsys into dstDir, preserving their
// relative paths and creating parent directories as needed.
func WriteEmbeddedFS(fsys fs.FS, dstDir string) error {
	return fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !safeRelativePath(path) {
			return fmt.Errorf("unsafe embedded file path: %s", path)
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
}
