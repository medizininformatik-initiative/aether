package services

import (
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"path"
	"path/filepath"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/ui"
)

// DownloadFromURL downloads FHIR NDJSON files from an HTTP URL to the job's import directory
// If compress is true, the downloaded file will be compressed with zstd
// If showProgress is true, a spinner shows the download
// Returns list of downloaded files and any error
func DownloadFromURL(url string, destinationDir string, httpClient *HTTPClient, logger *lib.Logger, showProgress bool, compress bool, compressionLevel string) ([]models.FHIRDataFile, error) {
	if err := os.MkdirAll(destinationDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create destination directory: %w", err)
	}

	logger.Info("Downloading from URL", "url", url, "destination", destinationDir)

	fileName, err := fileNameFromURL(url)
	if err != nil {
		return nil, err
	}
	if !models.IsValidFHIRFile(fileName) {
		fileName = fileName + ".ndjson"
	}

	outputFileName := lib.GetCompressedFilename(fileName, compress)
	destPath := filepath.Join(destinationDir, outputFileName)

	destFile, err := os.Create(destPath)
	if err != nil {
		return nil, fmt.Errorf("failed to create destination file: %w", err)
	}

	var writer io.WriteCloser = destFile
	if compress {
		compWriter, err := lib.CreateCompressedWriter(destFile, compressionLevel)
		if err != nil {
			_ = destFile.Close()
			return nil, fmt.Errorf("failed to create compressed writer: %w", err)
		}
		writer = compWriter
	}

	spinner := ui.NewSpinner(fmt.Sprintf("Connecting to %s", url))
	if showProgress {
		spinner.Start()
	}

	bytesDownloaded, err := httpClient.Download(url, writer)

	// The compressed writer holds data in a buffer, so a write failure can
	// surface at close time. Keep every close error, not just the first.
	err = errors.Join(err, writer.Close())
	if compress {
		err = errors.Join(err, destFile.Close())
	}

	if showProgress {
		spinner.Stop(err == nil)
		if err == nil && bytesDownloaded > 0 {
			logger.Info("Download completed", "bytes", bytesDownloaded, "file", outputFileName)
		}
	}

	if err != nil {
		_ = os.Remove(destPath)
		return nil, fmt.Errorf("download failed: %w", err)
	}

	fileInfo, err := os.Stat(destPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read the size of the downloaded file: %w", err)
	}
	fileSize := fileInfo.Size()

	lineCount, countErr := lib.CountResourcesInFile(destPath)
	if countErr != nil {
		logger.Warn("Failed to count resources", "file", outputFileName, "error", countErr)
		lineCount = 0
	}

	logger.Info("File downloaded successfully", "file", outputFileName, "size", fileSize, "resources", lineCount, "compressed", compress)

	downloadedFile := models.FHIRDataFile{
		FileName:   outputFileName,
		FilePath:   outputFileName, // Relative to job import directory
		FileSize:   fileSize,
		SourceStep: models.StepHttpImport,
		LineCount:  lineCount,
		CreatedAt:  lib.GetFileModTime(destPath),
	}

	return []models.FHIRDataFile{downloadedFile}, nil
}

// fileNameFromURL returns the last element of the URL path. The query string
// and the fragment are not part of the name. A URL with no path gives the host.
func fileNameFromURL(rawURL string) (string, error) {
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse URL: %w", err)
	}
	if name := path.Base(u.Path); u.Path != "" && name != "/" && name != "." {
		return name, nil
	}
	return u.Hostname(), nil
}
