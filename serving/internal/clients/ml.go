// Package clients wraps the ML plane's stage contracts (embed, sparse, rerank,
// NLI) as thin HTTP clients.
package clients

import (
	"context"
	"fmt"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
)

type MLClient struct {
	client *httputil.JSONClient
}

func NewMLClient(baseURL string, timeout time.Duration) *MLClient {
	return &MLClient{client: httputil.NewJSONClient("ml-api", baseURL, timeout)}
}

func (c *MLClient) Embed(ctx context.Context, tenantID string, texts []string) ([][]float64, error) {
	var response contracts.EmbedResponse
	request := contracts.EmbedRequest{TenantID: tenantID, Texts: texts}
	if err := c.client.PostJSON(ctx, "/v1/embed", request, &response); err != nil {
		return nil, err
	}
	if len(response.Vectors) != len(texts) {
		return nil, fmt.Errorf("ml embed: expected %d vectors, got %d", len(texts), len(response.Vectors))
	}
	return response.Vectors, nil
}

func (c *MLClient) Sparse(ctx context.Context, texts []string) ([]contracts.SparseVector, error) {
	var response contracts.SparseResponse
	if err := c.client.PostJSON(ctx, "/v1/sparse", contracts.SparseRequest{Texts: texts}, &response); err != nil {
		return nil, err
	}
	if len(response.Vectors) != len(texts) {
		return nil, fmt.Errorf("ml sparse: expected %d vectors, got %d", len(texts), len(response.Vectors))
	}
	return response.Vectors, nil
}

func (c *MLClient) Rerank(ctx context.Context, queryText string, documents []contracts.RerankDocument) ([]float64, error) {
	var response contracts.RerankResponse
	request := contracts.RerankRequest{Query: queryText, Documents: documents}
	if err := c.client.PostJSON(ctx, "/v1/rerank", request, &response); err != nil {
		return nil, err
	}
	if len(response.Scores) != len(documents) {
		return nil, fmt.Errorf("ml rerank: expected %d scores, got %d", len(documents), len(response.Scores))
	}
	return response.Scores, nil
}

func (c *MLClient) NLI(ctx context.Context, premise, hypothesis string) (contracts.NLIResponse, error) {
	var response contracts.NLIResponse
	request := contracts.NLIRequest{Premise: premise, Hypothesis: hypothesis}
	if err := c.client.PostJSON(ctx, "/v1/nli", request, &response); err != nil {
		return contracts.NLIResponse{}, err
	}
	if response.Verdict == "" {
		return contracts.NLIResponse{}, fmt.Errorf("ml nli: empty verdict")
	}
	return response, nil
}

func (c *MLClient) Health(ctx context.Context) error {
	return c.client.GetJSON(ctx, "/healthz", nil)
}
