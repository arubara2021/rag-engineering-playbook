package index

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"

	"ragplatform/internal/contracts"
)

// FileStore serves the JSON snapshot written by ingestion's FileIndexStore.
// It caches the parsed snapshot and reloads when the file's mtime or size
// changes, so cross-process ingestion is picked up immediately.
type FileStore struct {
	path string

	mu      sync.Mutex
	cached  *contracts.IndexSnapshot
	modTime int64
	size    int64
}

func NewFileStore(path string) *FileStore {
	if path == "" {
		path = "data/index.json"
	}
	return &FileStore{path: path}
}

func (s *FileStore) Meta(_ context.Context) (contracts.IndexMeta, error) {
	snapshot, err := s.snapshot()
	if err != nil {
		return contracts.IndexMeta{}, err
	}
	gen := snapshot.IndexGen
	if gen <= 0 {
		gen = 1
	}
	return contracts.IndexMeta{
		IndexGen:  gen,
		UpdatedAt: snapshot.UpdatedAt,
		Chunks:    len(snapshot.Chunks),
		Documents: len(snapshot.Documents),
		Backend:   "file",
	}, nil
}

func (s *FileStore) snapshot() (*contracts.IndexSnapshot, error) {
	info, err := os.Stat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return emptySnapshot(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat index snapshot: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil && info.ModTime().UnixNano() == s.modTime && info.Size() == s.size {
		return s.cached, nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return nil, fmt.Errorf("read index snapshot: %w", err)
	}
	var snapshot contracts.IndexSnapshot
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, fmt.Errorf("decode index snapshot %s: %w", s.path, err)
	}
	if snapshot.Documents == nil {
		snapshot.Documents = map[string]any{}
	}
	if snapshot.Parents == nil {
		snapshot.Parents = map[string]contracts.ParentUnit{}
	}
	s.cached = &snapshot
	s.modTime = info.ModTime().UnixNano()
	s.size = info.Size()
	return s.cached, nil
}

func emptySnapshot() *contracts.IndexSnapshot {
	return &contracts.IndexSnapshot{
		Documents: map[string]any{},
		Parents:   map[string]contracts.ParentUnit{},
	}
}

type channelScore struct {
	index int
	score float64
}

func (s *FileStore) Search(ctx context.Context, req SearchRequest) ([]ScoredChunk, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapshot, err := s.snapshot()
	if err != nil {
		return nil, err
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 20
	}
	denseWeight, sparseWeight := effectiveWeights(req.DenseWeight, req.SparseWeight)

	// Tenant pushdown: only this tenant's chunks are scored at all.
	dense := make([]channelScore, 0, 32)
	sparse := make([]channelScore, 0, 32)
	for i, item := range snapshot.Chunks {
		if item.Chunk.TenantID != req.TenantID {
			continue
		}
		if len(req.DenseVector) > 0 && len(item.DenseVector) == len(req.DenseVector) {
			if score := cosine(req.DenseVector, item.DenseVector); score > 0 {
				dense = append(dense, channelScore{index: i, score: score})
			}
		}
		if len(req.SparseIndices) > 0 && len(item.SparseIndices) > 0 {
			if score := sparseDot(req.SparseIndices, req.SparseValues, item.SparseIndices, item.SparseValues); score > 0 {
				sparse = append(sparse, channelScore{index: i, score: score})
			}
		}
	}

	sortChannel(dense, snapshot.Chunks)
	sortChannel(sparse, snapshot.Chunks)
	if limit := channelLimit(topK); len(dense) > limit {
		dense = dense[:limit]
	}
	if limit := channelLimit(topK); len(sparse) > limit {
		sparse = sparse[:limit]
	}

	type fused struct {
		index      int
		rrf        float64
		denseRank  int
		sparseRank int
	}
	byIndex := make(map[int]*fused, len(dense)+len(sparse))
	lookup := func(index int) *fused {
		item, ok := byIndex[index]
		if !ok {
			item = &fused{index: index}
			byIndex[index] = item
		}
		return item
	}
	for rank, item := range dense {
		f := lookup(item.index)
		f.denseRank = rank + 1
	}
	for rank, item := range sparse {
		f := lookup(item.index)
		f.sparseRank = rank + 1
	}
	fusedList := make([]*fused, 0, len(byIndex))
	for _, item := range byIndex {
		item.rrf = RRFScoreWeighted(item.denseRank, item.sparseRank, denseWeight, sparseWeight)
		fusedList = append(fusedList, item)
	}
	sort.Slice(fusedList, func(i, j int) bool {
		if fusedList[i].rrf != fusedList[j].rrf {
			return fusedList[i].rrf > fusedList[j].rrf
		}
		return snapshot.Chunks[fusedList[i].index].Chunk.ChunkID < snapshot.Chunks[fusedList[j].index].Chunk.ChunkID
	})
	if limit := fusedLimit(topK); len(fusedList) > limit {
		fusedList = fusedList[:limit]
	}

	results := make([]ScoredChunk, 0, len(fusedList))
	for _, f := range fusedList {
		item := snapshot.Chunks[f.index]
		parent := item.Parent
		if parent.Text == "" {
			if stored, ok := snapshot.Parents[item.Chunk.ParentID]; ok {
				parent = stored
			}
		}
		scored := ScoredChunk{
			Chunk:    item.Chunk,
			Parent:   parent,
			RRFScore: f.rrf,
		}
		if f.denseRank > 0 {
			rank := f.denseRank
			scored.DenseRank = &rank
		}
		if f.sparseRank > 0 {
			rank := f.sparseRank
			scored.SparseRank = &rank
		}
		switch {
		case f.denseRank > 0 && f.sparseRank > 0:
			scored.ChannelAttribution = []string{"dense", "sparse"}
		case f.denseRank > 0:
			scored.ChannelAttribution = []string{"dense"}
		default:
			scored.ChannelAttribution = []string{"sparse"}
		}
		results = append(results, scored)
	}
	return results, nil
}

func sortChannel(items []channelScore, chunks []contracts.IndexedChunk) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return chunks[items[i].index].Chunk.ChunkID < chunks[items[j].index].Chunk.ChunkID
	})
}
