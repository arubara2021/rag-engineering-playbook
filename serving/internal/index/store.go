// Package index defines the retrieval-side storage abstraction.
//
// Two adapters implement Store: FileStore (a local JSON snapshot written by the
// Python ingestion plane, default for the walking skeleton) and QdrantStore (the
// production hybrid vector + sparse engine). Both enforce tenant pushdown before
// scoring so cross-tenant records never enter fusion.
package index

import (
	"context"
	"math"
	"sort"
	"time"

	"ragplatform/internal/contracts"
)

const rrfK = 60.0

type SearchRequest struct {
	TenantID      string
	IndexGen      int
	DenseVector   []float64
	SparseIndices []int
	SparseValues  []float64
	TopK          int
	DenseWeight   float64
	SparseWeight  float64
}

type ScoredChunk struct {
	Chunk              contracts.ChunkUnit
	Parent             contracts.ParentUnit
	DenseRank          *int
	SparseRank         *int
	RRFScore           float64
	ChannelAttribution []string
}

type Store interface {
	Meta(ctx context.Context) (contracts.IndexMeta, error)
	Search(ctx context.Context, req SearchRequest) ([]ScoredChunk, error)
}

type Config struct {
	Backend          string
	IndexFile        string
	QdrantURL        string
	QdrantCollection string
	IndexGen         int
	Timeout          time.Duration
}

func Build(cfg Config) Store {
	if cfg.Backend == "qdrant" {
		if cfg.Timeout <= 0 {
			cfg.Timeout = 10 * time.Second
		}
		return NewQdrantStore(cfg.QdrantURL, cfg.QdrantCollection, cfg.IndexGen, cfg.Timeout)
	}
	return NewFileStore(cfg.IndexFile)
}

// RRFScoreWeighted computes weighted reciprocal-rank fusion for one item.
// denseRank/sparseRank are 1-based and 0 when the channel did not return the item.
func RRFScoreWeighted(denseRank, sparseRank int, denseWeight, sparseWeight float64) float64 {
	score := 0.0
	if denseRank > 0 {
		score += denseWeight / (rrfK + float64(denseRank))
	}
	if sparseRank > 0 {
		score += sparseWeight / (rrfK + float64(sparseRank))
	}
	return score
}

func cosine(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	dot, normA, normB := 0.0, 0.0, 0.0
	for i := range a {
		dot += a[i] * b[i]
		normA += a[i] * a[i]
		normB += b[i] * b[i]
	}
	if normA == 0 || normB == 0 {
		return 0
	}
	return dot / (math.Sqrt(normA) * math.Sqrt(normB))
}

func sparseDot(queryIdx []int, queryVals []float64, docIdx []int, docVals []float64) float64 {
	if len(queryIdx) == 0 || len(docIdx) == 0 {
		return 0
	}
	if len(queryIdx) != len(queryVals) || len(docIdx) != len(docVals) {
		return 0
	}
	if !sort.IntsAreSorted(queryIdx) || !sort.IntsAreSorted(docIdx) {
		return sparseDotUnordered(queryIdx, queryVals, docIdx, docVals)
	}
	score := 0.0
	i, j := 0, 0
	for i < len(queryIdx) && j < len(docIdx) {
		switch {
		case queryIdx[i] == docIdx[j]:
			score += queryVals[i] * docVals[j]
			i++
			j++
		case queryIdx[i] < docIdx[j]:
			i++
		default:
			j++
		}
	}
	return score
}

func sparseDotUnordered(queryIdx []int, queryVals []float64, docIdx []int, docVals []float64) float64 {
	values := make(map[int]float64, len(queryIdx))
	for i, index := range queryIdx {
		values[index] += queryVals[i]
	}
	score := 0.0
	for j, index := range docIdx {
		if weight, ok := values[index]; ok {
			score += weight * docVals[j]
		}
	}
	return score
}

func effectiveWeights(dense, sparse float64) (float64, float64) {
	if dense <= 0 && sparse <= 0 {
		return 0.6, 0.4
	}
	if dense < 0 {
		dense = 0
	}
	if sparse < 0 {
		sparse = 0
	}
	if dense == 0 && sparse == 0 {
		return 0.6, 0.4
	}
	return dense, sparse
}

func fusedLimit(topK int) int {
	if topK <= 0 {
		topK = 20
	}
	limit := topK * 3
	if limit < 20 {
		limit = 20
	}
	if limit > 60 {
		limit = 60
	}
	return limit
}

func channelLimit(topK int) int {
	if topK <= 0 {
		topK = 20
	}
	limit := topK * 5
	if limit < 50 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return limit
}
