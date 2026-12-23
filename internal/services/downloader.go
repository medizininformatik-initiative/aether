package services

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/models"
	"github.com/medizininformatik-initiative/aether/internal/ui"
)

// DownloadFromURL downloads FHIR NDJSON files from an HTTP URL to the job's import directory
// If compress is true, the downloaded file will be compressed with zstd
// Supports progress tracking via progress bar
// Returns list of downloaded files and any error
func DownloadFromURL(url string, destinationDir string, httpClient *HTTPClient, logger *lib.Logger, showProgress bool, compress bool, compressionLevel string) ([]models.FHIRDataFile, error) {
	if err := os.MkdirAll(destinationDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create destination directory: %w", err)
	}

	logger.Info("Downloading from URL", "url", url, "destination", destinationDir)

	fileName := filepath.Base(url)
	// filepath.Base on HTTP URLs extracts from full URL string, so it always
	// returns a valid filename (e.g., "server.com" for "http://server.com/")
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

	fileInfo, statErr := os.Stat(destPath)
	var fileSize int64
	createdAt := time.Now()
	if statErr == nil {
		fileSize = fileInfo.Size()
		createdAt = fileInfo.ModTime()
	} else {
		// Fallback to bytesDownloaded if stat fails (defensive)
		fileSize = bytesDownloaded
	}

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
		CreatedAt:  createdAt,
	}

	return []models.FHIRDataFile{downloadedFile}, nil
}

// DownloadFromURLWithProgress downloads a file with detailed progress tracking
// If compress is true, the downloaded file will be compressed with zstd
// Shows progress bar with percentage, ETA, and throughput for user feedback
func DownloadFromURLWithProgress(url string, destinationDir string, httpClient *HTTPClient, logger *lib.Logger, compress bool, compressionLevel string) ([]models.FHIRDataFile, error) {
	if err := os.MkdirAll(destinationDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create destination directory: %w", err)
	}

	logger.Info("Downloading from URL", "url", url)

	fileName := filepath.Base(url)
	// filepath.Base on HTTP URLs extracts from full URL string, so it always
	// returns a valid filename (e.g., "server.com" for "http://server.com/")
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
	spinner.Start()

	progressCallback := func(bytes int64) {
		_ = bytes
	}

	bytesDownloaded, err := httpClient.DownloadWithProgress(url, writer, progressCallback)

	// The compressed writer holds data in a buffer, so a write failure can
	// surface at close time. Keep every close error, not just the first.
	err = errors.Join(err, writer.Close())
	if compress {
		err = errors.Join(err, destFile.Close())
	}
	spinner.Stop(err == nil)

	if err != nil {
		_ = os.Remove(destPath)
		return nil, fmt.Errorf("download failed: %w", err)
	}

	fileInfo, statErr := os.Stat(destPath)
	var fileSize int64
	createdAt := time.Now()
	if statErr == nil {
		fileSize = fileInfo.Size()
		createdAt = fileInfo.ModTime()
	} else {
		// Fallback to bytesDownloaded if stat fails (defensive)
		fileSize = bytesDownloaded
	}

	lineCount, _ := lib.CountResourcesInFile(destPath)

	logger.Info("Download completed", "file", outputFileName, "size", fileSize, "resources", lineCount, "compressed", compress)

	downloadedFile := models.FHIRDataFile{
		FileName:   outputFileName,
		FilePath:   outputFileName,
		FileSize:   fileSize,
		SourceStep: models.StepHttpImport,
		LineCount:  lineCount,
		CreatedAt:  createdAt,
	}

	return []models.FHIRDataFile{downloadedFile}, nil
}
