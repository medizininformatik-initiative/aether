package integration

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/medizininformatik-initiative/aether/internal/lib"
	"github.com/medizininformatik-initiative/aether/internal/send"
	"github.com/medizininformatik-initiative/aether/internal/testsupport/testhelpers"
)

func TestSend_S3Upload_CancelledContextStopsSendBeforeUpload(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := send.Send(ctx, req, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, mock.UploadedKeys)
}

func TestSend_S3Upload_TimeoutLimitsEachUploadNotTheWholeSend(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	mock.UploadDelay = 100 * time.Millisecond
	req := testhelpers.S3ResumeRequest(t, "a.csv", "b.csv", "c.csv", "d.csv")
	req.Config.S3.Timeout = 300 * time.Millisecond

	start := time.Now()
	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.NoError(t, err)
	assert.Len(t, mock.UploadedKeys, 4)
	assert.Greater(t, time.Since(start), req.Config.S3.Timeout, "the uploads together take longer than the timeout")
}

func TestSend_S3Upload_UploadLongerThanTimeoutFails(t *testing.T) {
	mock := testhelpers.InstallMockS3(t)
	mock.UploadDelay = 5 * time.Second
	req := testhelpers.S3ResumeRequest(t, "a.csv")
	req.Config.S3.Timeout = 50 * time.Millisecond

	_, err := send.Send(context.Background(), req, lib.NewLogger(lib.LogLevelError))

	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Empty(t, mock.UploadedKeys)
	assert.Contains(t, err.Error(), filepath.Base(req.Files[0].Path))
}
