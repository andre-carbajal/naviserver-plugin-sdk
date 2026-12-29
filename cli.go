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
	if len(os.Args) >= 2 && (os.Args[1] == "--write-assets" || os.Args[1] == "--write-ui" || os.Args[1] == "--manifest") {
		if err := RunCLIWithIO(context.Background(), os.Args[1:], os.Stdin, os.Stdout, opts); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	protocol := os.Stdout
	os.Stdout = os.Stderr
	if err := RunCLIWithIO(context.Background(), os.Args[1:], os.Stdin, protocol, opts); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// RunCLIWithIO executes the plugin CLI flags or RPC server using explicit streams.
func RunCLIWithIO(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, opts CLIOptions) error {
	if len(args) == 2 && args[0] == "--write-assets" {
		if opts.WriteAssets == nil {
			return errors.New("plugin does not provide assets")
		}
		return opts.WriteAssets(args[1])
	}
	if len(args) == 2 && args[0] == "--write-ui" {
		if opts.WriteUI != nil {
			return opts.WriteUI(args[1])
		}
		if len(opts.UIFiles) == 0 {
			return errors.New("plugin does not provide UI files")
		}
		if err := os.MkdirAll(args[1], 0755); err != nil {
			return err
		}
		for name, content := range opts.UIFiles {
			target := filepath.Join(args[1], filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			if err := os.WriteFile(target, content, 0644); err != nil {
				return err
			}
		}
		return nil
	}
	if len(args) == 1 && args[0] == "--manifest" {
		if opts.Manifest == nil {
			return errors.New("plugin manifest callback is nil")
		}
		return json.NewEncoder(stdout).Encode(opts.Manifest())
	}
	if opts.Handle == nil {
		return errors.New("plugin RPC handler is nil")
	}
	return Serve(ctx, stdin, stdout, opts.Handle)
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
