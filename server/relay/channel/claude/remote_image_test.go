package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClaudeRemoteImageURLCountBeforeConversion(t *testing.T) {
	const imageURL = "https://images.example.test/photo.png"
	remote := dto.MediaContent{
		Type:     dto.ContentTypeImageURL,
		ImageUrl: &dto.MessageImageUrl{Url: imageURL},
	}
	inline := dto.MediaContent{
		Type: dto.ContentTypeImageURL,
		ImageUrl: &dto.MessageImageUrl{
			Url: "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aRukAAAAASUVORK5CYII=",
		},
	}
	messages := []dto.Message{{Role: "user"}, {Role: "assistant"}, {Role: "user"}}
	first := make([]dto.MediaContent, 10)
	last := make([]dto.MediaContent, 6)
	for i := range first {
		first[i] = remote
	}
	for i := range last {
		last[i] = remote
	}
	messages[0].SetMediaContent(append(first, inline))
	messages[1].SetStringContent("Received.")
	messages[2].SetMediaContent(last)
	require.NoError(t, ValidateRemoteImageURLCount(messages))

	messages[2].SetMediaContent(append(last, remote))
	require.ErrorContains(t, ValidateRemoteImageURLCount(messages), "at most 16 remote image_url")
	// A regression must not make this test perform network I/O.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	converted, err := RequestOpenAI2ClaudeMessage(c, dto.GeneralOpenAIRequest{
		Model: "claude-3-5-sonnet", Messages: messages,
	})
	require.Nil(t, converted)
	require.ErrorContains(t, err, "at most 16 remote image_url")
}
