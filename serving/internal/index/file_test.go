package index

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ragplatform/internal/contracts"
)

func writeSnapshot(t *testing.T, path string, snapshot contracts.IndexSnapshot) {
	t.Helper()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
}

func testChunk(id, tenant, doc string, dense []float64, sparseIdx []int, sparseVals []float64) contracts.IndexedChunk {
	return contracts.IndexedChunk{
		Chunk: contracts.ChunkUnit{
			ChunkID:         id,
			ParentID:        "par_" + id,
			TenantID:        tenant,
			DocumentID:      doc,
			DocumentVersion: 1,
			IndexGen:        1,
			Modality:        "prose",
			IndexText:       "index text for " + id,
			PayloadText:     "payload text for " + id,
			PageAnchors:     []int{1},
			BBoxes:          []contracts.BBox{{X0: 1, Y0: 2, X1: 3, Y1: 4}},
		},
		Parent: contracts.ParentUnit{
			ParentID:    "par_" + id,
			TenantID:    tenant,
			DocumentID:  doc,
			Text:        "parent text for " + id,
			PageAnchors: []int{1},
			BBoxes:      []contracts.BBox{},
		},
		DenseVector:   dense,
		SparseIndices: sparseIdx,
		SparseValues:  sparseVals,
	}
}

func TestFileStoreTenantPushdownAndRRF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	snapshot := contracts.IndexSnapshot{
		IndexGen:  3,
		UpdatedAt: "2026-01-01T00:00:00+00:00",
		Documents: map[string]any{"t_a:doc1": map[string]any{"chunks": 3}},
		Chunks: []contracts.IndexedChunk{
			testChunk("chk_a_both", "t_a", "doc1", []float64{1, 0}, []int{1, 2}, []float64{1, 1}),
			testChunk("chk_a_dense", "t_a", "doc1", []float64{0.8, 0.6}, []int{9}, []float64{1}),
			testChunk("chk_a_sparse", "t_a", "doc1", []float64{0, 1}, []int{2, 3}, []float64{1, 1}),
			testChunk("chk_b_top", "t_b", "doc2", []float64{1, 0}, []int{1, 2}, []float64{1, 1}),
		},
		Parents: map[string]contracts.ParentUnit{},
	}
	writeSnapshot(t, path, snapshot)
	store := NewFileStore(path)

	meta, err := store.Meta(context.Background())
	if err != nil {
		t.Fatalf("meta: %v", err)
	}
	if meta.IndexGen != 3 || meta.Chunks != 4 || meta.Documents != 1 || meta.Backend != "file" {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	results, err := store.Search(context.Background(), SearchRequest{
		TenantID:      "t_a",
		DenseVector:   []float64{1, 0},
		SparseIndices: []int{1, 2},
		SparseValues:  []float64{1, 1},
		TopK:          10,
		DenseWeight:   0.6,
		SparseWeight:  0.4,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("expected 3 tenant results, got %d", len(results))
	}
	for _, hit := range results {
		if hit.Chunk.TenantID != "t_a" {
			t.Fatalf("tenant leak in results: %s", hit.Chunk.ChunkID)
		}
	}
	top := results[0]
	if top.Chunk.ChunkID != "chk_a_both" {
		t.Fatalf("expected dual-channel chunk first, got %s", top.Chunk.ChunkID)
	}
	if top.DenseRank == nil || *top.DenseRank != 1 || top.SparseRank == nil || *top.SparseRank != 1 {
		t.Fatalf("expected dense and sparse rank 1, got %+v", top)
	}
	if len(top.ChannelAttribution) != 2 || top.ChannelAttribution[0] != "dense" {
		t.Fatalf("unexpected channel attribution: %v", top.ChannelAttribution)
	}
	if top.RRFScore <= results[1].RRFScore {
		t.Fatalf("expected fused score ordering, got %f <= %f", top.RRFScore, results[1].RRFScore)
	}
	if top.Parent.Text == "" {
		t.Fatalf("parent text missing")
	}

	other, err := store.Search(context.Background(), SearchRequest{
		TenantID:      "t_b",
		DenseVector:   []float64{1, 0},
		SparseIndices: []int{1, 2},
		SparseValues:  []float64{1, 1},
		TopK:          10,
	})
	if err != nil {
		t.Fatalf("search t_b: %v", err)
	}
	if len(other) != 1 || other[0].Chunk.ChunkID != "chk_b_top" {
		t.Fatalf("expected only tenant b chunk, got %+v", other)
	}

	empty, err := store.Search(context.Background(), SearchRequest{
		TenantID:    "t_unknown",
		DenseVector: []float64{1, 0},
		TopK:        10,
	})
	if err != nil {
		t.Fatalf("search unknown tenant: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected no results for unknown tenant, got %d", len(empty))
	}
}

func TestFileStoreReloadsOnChangeAndHandlesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	store := NewFileStore(path)

	meta, err := store.Meta(context.Background())
	if err != nil {
		t.Fatalf("meta missing: %v", err)
	}
	if meta.IndexGen != 1 || meta.Chunks != 0 {
		t.Fatalf("unexpected empty meta: %+v", meta)
	}

	writeSnapshot(t, path, contracts.IndexSnapshot{
		IndexGen: 2,
		Chunks:   []contracts.IndexedChunk{testChunk("chk_1", "t", "d", []float64{1}, []int{1}, []float64{1})},
	})
	meta, err = store.Meta(context.Background())
	if err != nil {
		t.Fatalf("meta reload: %v", err)
	}
	if meta.IndexGen != 2 || meta.Chunks != 1 {
		t.Fatalf("expected reloaded snapshot, got %+v", meta)
	}

	// A write with a different size must invalidate the cached snapshot.
	writeSnapshot(t, path, contracts.IndexSnapshot{IndexGen: 5})
	meta, err = store.Meta(context.Background())
	if err != nil {
		t.Fatalf("meta second reload: %v", err)
	}
	if meta.IndexGen != 5 || meta.Chunks != 0 {
		t.Fatalf("expected second reload, got %+v", meta)
	}
}
