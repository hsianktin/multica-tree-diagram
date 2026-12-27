package llm

import (
	"context"
	"fmt"

	openai "github.com/openai/openai-go/v3"
)

// Embed converts one piece of text to a vector in the requested model's embedding space.
func (c *Client) Embed(ctx context.Context, model, input string, dimensions int64) ([]float64, error) {
	if !c.Enabled() {
		return nil, ErrNotConfigured
	}
	result, err := c.sdk.Embeddings.New(ctx, openai.EmbeddingNewParams{
		Model:          model,
		Input:          openai.EmbeddingNewParamsInputUnion{OfString: openai.String(input)},
		Dimensions:     openai.Int(dimensions),
		EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat,
	})
	if err != nil {
		return nil, err
	}
	if len(result.Data) != 1 || int64(len(result.Data[0].Embedding)) != dimensions {
		return nil, fmt.Errorf("llm: expected one embedding with %d dimensions", dimensions)
	}
	return result.Data[0].Embedding, nil
}
