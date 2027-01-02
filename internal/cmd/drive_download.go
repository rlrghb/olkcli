package cmd

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/rlrghb/olkcli/internal/outfmt"
)

const (
	// maxSmallDownload is the threshold for in-memory download (50 MB).
	maxSmallDownload = 50 << 20
	// maxDriveDownload is the hard limit for CLI downloads (2 GB).
	maxDriveDownload = 2 << 30
)

// DriveDownloadCmd downloads a file.
type DriveDownloadCmd struct {
	ID      string `arg:"" help:"Item ID"`
	Output  string `help:"Output directory" short:"o" default:"." type:"path"`
	DriveID string `help:"Drive ID (default: primary drive)" name:"drive-id" env:"OLK_DRIVE_ID"`
}

func (c *DriveDownloadCmd) Run(ctx *RunContext) error {
	if looksLikePath(c.ID) {
		return fmt.Errorf("argument looks like a path; use 'olk drive ls %s' to find item IDs", c.ID)
	}

	driveID, err := resolveDriveID(ctx, c.DriveID)
	if err != nil {
		return err
	}

	client, err := ctx.GraphClient()
	if err != nil {
		return err
	}

	// Get metadata first
	item, err := client.GetDriveItem(ctx.Ctx, driveID, c.ID)
	if err != nil {
		return err
	}

	if item.ItemType == driveItemTypeFolder {
		return fmt.Errorf("cannot download a folder; use a file item ID")
	}

	if item.Size > maxDriveDownload {
		return fmt.Errorf("file too large: %s (max %s)", formatBytes(item.Size), formatBytes(maxDriveDownload))
	}

	if ctx.Flags.DryRun {
		fmt.Printf("Would download %s (%s) to %s\n",
			outfmt.Sanitize(item.Name), formatBytes(item.Size), outfmt.Sanitize(c.Output))
		return nil
	}

	outDir, err := ctx.saveDir(c.Output)
	if err != nil {
		return err
	}

	filename := sanitizeFilename(item.Name)

	txCtx, txCancel := ctx.TransferContext()
	defer txCancel()

	if item.Size <= maxSmallDownload {
		// Small file: in-memory download
		content, err := client.DownloadDriveItem(txCtx, driveID, c.ID)
		if err != nil {
			return err
		}
		written, err := ctx.writeNew(outDir, filename, content)
		if err != nil {
			return fmt.Errorf("writing file: %w", err)
		}
		return printDownloaded(ctx, written, item.Size)
	}

	// Large file: streaming download via download URL
	if item.DownloadURL == "" {
		return fmt.Errorf("no download URL available for this item; try a smaller file or use the web interface")
	}
	if err := validateGraphURL(item.DownloadURL); err != nil {
		return fmt.Errorf("download URL rejected: %w", err)
	}

	f, finalPath, err := ctx.createNew(outDir, filename)
	if err != nil {
		return fmt.Errorf("creating output file: %w", err)
	}

	cleanupFile := func() {
		f.Close()
		os.Remove(finalPath)
	}

	req, err := http.NewRequestWithContext(txCtx, http.MethodGet, item.DownloadURL, http.NoBody)
	if err != nil {
		cleanupFile()
		return fmt.Errorf("creating download request failed")
	}

	resp, err := hardenedDownloadClient().Do(req)
	if err != nil {
		cleanupFile()
		return fmt.Errorf("downloading file failed (check network connectivity)")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		cleanupFile()
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	if err := copyDeclared(f, resp.Body, item.Size); err != nil {
		cleanupFile()
		return err
	}

	if err := f.Close(); err != nil {
		os.Remove(finalPath)
		return fmt.Errorf("writing file: %w", err)
	}
	return printDownloaded(ctx, finalPath, item.Size)
}

// printDownloaded reports a completed download: the saved path under --json,
// a terminal-safe confirmation otherwise.
func printDownloaded(ctx *RunContext, saved string, size int64) error {
	if ctx.Flags.JSON {
		return ctx.Printer().PrintJSON(savedFile{Path: saved}, 1, "")
	}
	fmt.Printf("Downloaded %s (%s)\n", outfmt.Sanitize(filepath.Base(saved)), formatBytes(size))
	return nil
}

// createExclusive creates path with create, which must refuse an existing file,
// trying numeric suffixes like file(1).pdf on collision. Returns the open file
// handle and the final path used.
func createExclusive(create func(string) (*os.File, error), path string) (*os.File, string, error) {
	ext := filepath.Ext(path)
	base := path[:len(path)-len(ext)]
	for i := 0; i < 1000; i++ {
		candidate := path
		if i > 0 {
			candidate = fmt.Sprintf("%s(%d)%s", base, i, ext)
		}
		f, err := create(candidate)
		if err == nil {
			return f, candidate, nil
		}
		if !os.IsExist(err) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("could not find available filename for %s after 1000 attempts", filepath.Base(path))
}

// safeCreateFile opens a file for writing with O_EXCL to prevent overwriting.
// If the file exists, it tries numeric suffixes like file(1).pdf.
// Returns the open file handle and the final path used.
func safeCreateFile(path string) (*os.File, string, error) {
	return createExclusive(func(p string) (*os.File, error) {
		return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}, path)
}

// copyDeclared copies exactly size bytes from src, refusing a body that is
// longer or shorter than the size the item's metadata declared.
func copyDeclared(dst io.Writer, src io.Reader, size int64) error {
	// One byte past the size shows a body that runs long.
	written, err := io.Copy(dst, io.LimitReader(src, size+1))
	switch {
	case err != nil:
		return fmt.Errorf("writing file: %w", err)
	case written > size:
		return fmt.Errorf("server sent more data than expected (%s declared), aborting", formatBytes(size))
	case written < size:
		return fmt.Errorf("download ended after %s of %s, aborting", formatBytes(written), formatBytes(size))
	}
	return nil
}
