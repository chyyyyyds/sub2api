package handler

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoBodyErrorReportsUploadFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"超限", &http.MaxBytesError{Limit: 8}, 413, "VIDEO_REQUEST_TOO_LARGE"},
		{"超时", os.ErrDeadlineExceeded, 408, "VIDEO_UPLOAD_TIMEOUT"},
		{"中断", io.ErrUnexpectedEOF, 400, "INVALID_VIDEO_REQUEST_BODY"},
		{"无效参数", errors.New("敏感素材正文"), 400, "INVALID_VIDEO_REQUEST_BODY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			WriteVideoBodyError(c, tc.err)
			require.Equal(t, tc.status, w.Code)
			require.Contains(t, w.Body.String(), tc.code)
			require.NotContains(t, w.Body.String(), "敏感素材正文")
		})
	}
}
