package index

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"ragplatform/internal/contracts"
	"ragplatform/internal/httputil"
)

// QdrantStore queries the production dual-vector collection. Dense and sparse
// vectors live on the same point, so a single tenant-filtered hybrid query
// returns aligned candidates before the local cross-encoder rerank.
type QdrantStore struct {
	collection string
	client     *httputil.JSONClient
	defaultGen int
}

func NewQdrantStore(baseURL, collection string, defaultGen int, timeout time.Duration) *QdrantStore {
	if collection == "" {
		collection = "rag_chunks"
	}
	if defaultGen <= 0 {
		defaultGen = 1
	}
	return &QdrantStore{
		collection: collection,
		client:     httputil.NewJSONClient("qdrant", baseURL, timeout),
		defaultGen: defaultGen,
	}
}

func (s *QdrantStore) Meta(ctx context.Context) (contracts.IndexMeta, error) {
	var response struct {
		Result struct {
			PointsCount int `json:"points_count"`
		} `json:"result"`
	}
	path := "/collections/" + url.PathEscape(s.collection)
	if err := s.client.GetJSON(ctx, path, &response); err != nil {
		var httpErr *httputil.HTTPError
		if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
			return contracts.IndexMeta{IndexGen: s.defaultGen, Backend: "qdrant"}, nil
		}
		return contracts.IndexMeta{}, err
	}
	return contracts.IndexMeta{
		IndexGen: s.defaultGen,
		Chunks:   response.Result.PointsCount,
		Backend:  "qdrant",
	}, nil
}

func (s *QdrantStore) Search(ctx context.Context, req SearchRequest) ([]ScoredChunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 20
	}
	filter := map[string]any{
		"must": []any{
			map[string]any{"key": "tenant_id", "match": map[string]any{"value": req.TenantID}},
		},
	}
	prefetch := make([]any, 0, 2)
	if len(req.DenseVector) > 0 {
		prefetch = append(prefetch, map[string]any{
			"query":  req.DenseVector,
			"using":  "dense",
			"limit":  channelLimit(topK),
			"filter": filter,
		})
	}
	if len(req.SparseIndices) > 0 && len(req.SparseValues) == len(req.SparseIndices) {
		prefetch = append(prefetch, map[string]any{
			"query": map[string]any{
				"indices": req.SparseIndices,
				"values":  req.SparseValues,
			},
			"using":  "sparse",
			"limit":  channelLimit(topK),
			"filter": filter,
		})
	}
	if len(prefetch) == 0 {
		return nil, nil
	}

	body := map[string]any{
		"limit":        fusedLimit(topK),
		"with_payload": true,
		"filter":       filter,
	}
	if len(prefetch) == 1 {
		body["query"] = prefetch[0].(map[string]any)["query"]
		body["using"] = prefetch[0].(map[string]any)["using"]
	} else {
		body["prefetch"] = prefetch
		body["query"] = map[string]any{"fusion": "rrf"}
	}

	var response struct {
		Result struct {
			Points []struct {
				Score   float64        `json:"score"`
				Payload map[string]any `json:"payload"`
			} `json:"points"`
		} `json:"result"`
	}
	path := "/collections/" + url.PathEscape(s.collection) + "/points/query"
	if err := s.client.PostJSON(ctx, path, body, &response); err != nil {
		return nil, err
	}

	results := make([]ScoredChunk, 0, len(response.Result.Points))
	for _, point := range response.Result.Points {
		payload := point.Payload
		tenantID, _ := payload["tenant_id"].(string)
		if tenantID != req.TenantID {
			// Defense in depth: never trust a payload that violates pushdown.
			continue
		}
		chunkID, _ := payload["chunk_id"].(string)
		parentID, _ := payload["parent_id"].(string)
		if chunkID == "" {
			continue
		}
		chunk := contracts.ChunkUnit{
			ChunkID:         chunkID,
			ParentID:        parentID,
			TenantID:        tenantID,
			DocumentID:      stringValue(payload, "document_id"),
			DocumentVersion: intValue(payload, "document_version"),
			IndexGen:        intValue(payload, "index_gen"),
			Modality:        stringValue(payload, "modality"),
			ChildIndex:      intValue(payload, "child_index"),
			IndexText:       stringValue(payload, "index_text"),
			PayloadText:     stringValue(payload, "child_text"),
			PageAnchors:     intSlice(payload["page_anchors"]),
			BBoxes:          bboxSlice(payload["bboxes"]),
		}
		parent := contracts.ParentUnit{
			ParentID:        parentID,
			TenantID:        tenantID,
			DocumentID:      chunk.DocumentID,
			DocumentVersion: chunk.DocumentVersion,
			IndexGen:        chunk.IndexGen,
			Text:            stringValue(payload, "parent_text"),
			PageAnchors:     chunk.PageAnchors,
			BBoxes:          chunk.BBoxes,
			Modality:        chunk.Modality,
			HeadingPath:     []string{},
		}
		results = append(results, ScoredChunk{
			Chunk:              chunk,
			Parent:             parent,
			RRFScore:           point.Score,
			ChannelAttribution: []string{"hybrid"},
		})
	}
	return results, nil
}

func stringValue(payload map[string]any, key string) string {
	value, _ := payload[key].(string)
	return value
}

func intValue(payload map[string]any, key string) int {
	switch value := payload[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	default:
		return 0
	}
}

func intSlice(raw any) []int {
	items, ok := raw.([]any)
	if !ok {
		return []int{}
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		if number, ok := item.(float64); ok {
			out = append(out, int(number))
		}
	}
	return out
}

func bboxSlice(raw any) []contracts.BBox {
	items, ok := raw.([]any)
	if !ok {
		return []contracts.BBox{}
	}
	out := make([]contracts.BBox, 0, len(items))
	for _, item := range items {
		fields, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, contracts.BBox{
			X0: numberValue(fields, "x0"),
			Y0: numberValue(fields, "y0"),
			X1: numberValue(fields, "x1"),
			Y1: numberValue(fields, "y1"),
		})
	}
	return out
}

func numberValue(fields map[string]any, key string) float64 {
	if value, ok := fields[key].(float64); ok {
		return value
	}
	return 0
}
