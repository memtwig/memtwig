package vecindex

import (
	"container/heap"
	"hash/fnv"
	"math"
	"sort"
)

// Chunk flags stored per hot-plane row for zero-SQL pre-filtering.
const (
	FlagSuperseded uint8 = 1 << iota // inline ~~strike~~ / SUPERATO / SUPERSEDED
	FlagArchived                     // archive/ or archivio/ partition (normally never loaded)
)

const (
	// NoiseFloorMinChunks is the minimum vault size for an empirical noise floor.
	NoiseFloorMinChunks = 50
	// NoiseFloorPairs is the number of distinct-document random pairs sampled.
	NoiseFloorPairs = 200
	// DefaultCandidates is the RaBitQ candidate pool handed to exact SQ8 rescoring.
	DefaultCandidates = 100
)

// Entry is one input row for building a HotPlane. Provide either Vec (float32,
// any norm) or SQ8 codes + scale. Code, when non-nil and built by the same
// quantizer, is reused instead of re-encoding.
type Entry struct {
	ChunkID  int64
	DocID    int64
	Vault    string
	Flags    uint8
	Vec      []float32
	SQ8      []int8
	SQ8Scale float32
	Code     *Code
}

// HotPlane is an immutable (copy-on-write) in-RAM vector index. Rebuild a new
// one on mutation and swap it atomically; readers never lock.
type HotPlane struct {
	Dim                     int
	Q                       *Quantizer
	N                       int
	cw                      int      // code words per row
	codes                   []uint64 // N * cw contiguous bit-planes
	sumLvl, invCorr, sqNorm []float32
	sq8                     []int8 // N * Dim contiguous
	scale                   []float32
	norm                    []float32 // L2 norm of decoded SQ8 vector

	ChunkIDs []int64
	DocIDs   []int64
	VaultIdx []uint16
	Flags    []uint8
	Vaults   []string
	vaultPos map[string]uint16
	byChunk  map[int64]int32

	noise map[string]float32
	stats map[string][2]float32 // mu, sigma
	// Encoded counts rows that had no persisted code and were encoded in RAM.
	Encoded int
}

// Candidate is a hot-plane hit.
type Candidate struct {
	Row     int32
	ChunkID int64
	Score   float32 // RaBitQ estimate or exact cosine, depending on the producer
}

// Build constructs a HotPlane from entries. When q is nil a quantizer is derived
// from the entries' centroid with the given seed. Entries whose dimension differs
// from the majority dimension are skipped.
func Build(entries []Entry, q *Quantizer, seed uint64) (*HotPlane, error) {
	dimCount := map[int]int{}
	for i := range entries {
		if d := entryDim(&entries[i]); d > 0 {
			dimCount[d]++
		}
	}
	dim, best := 0, 0
	for d, c := range dimCount {
		if c > best || (c == best && d > dim) {
			dim, best = d, c
		}
	}
	hp := &HotPlane{vaultPos: map[string]uint16{}, byChunk: map[int64]int32{}, noise: map[string]float32{}, stats: map[string][2]float32{}}
	if dim == 0 {
		return hp, nil
	}
	if q != nil && q.Dim != dim {
		q = nil
	}
	rows := make([]int, 0, len(entries))
	for i := range entries {
		if entryDim(&entries[i]) == dim {
			rows = append(rows, i)
		}
	}
	n := len(rows)
	hp.Dim, hp.N = dim, n
	hp.sq8 = make([]int8, n*dim)
	hp.scale = make([]float32, n)
	hp.norm = make([]float32, n)
	hp.ChunkIDs = make([]int64, n)
	hp.DocIDs = make([]int64, n)
	hp.VaultIdx = make([]uint16, n)
	hp.Flags = make([]uint8, n)
	for r, i := range rows {
		e := &entries[i]
		dst := hp.sq8[r*dim : (r+1)*dim]
		if len(e.SQ8) == dim {
			copy(dst, e.SQ8)
			hp.scale[r] = e.SQ8Scale
		} else {
			hp.scale[r] = EncodeSQ8Into(dst, e.Vec)
		}
		hp.norm[r] = NormSQ8(dst, hp.scale[r])
		hp.ChunkIDs[r] = e.ChunkID
		hp.DocIDs[r] = e.DocID
		hp.Flags[r] = e.Flags
		vi, ok := hp.vaultPos[e.Vault]
		if !ok {
			vi = uint16(len(hp.Vaults))
			hp.Vaults = append(hp.Vaults, e.Vault)
			hp.vaultPos[e.Vault] = vi
		}
		hp.VaultIdx[r] = vi
		hp.byChunk[e.ChunkID] = int32(r)
	}
	rebuiltQ := q == nil
	if q == nil {
		cen := make([]float64, dim)
		validRows := 0
		for r := 0; r < n; r++ {
			v := hp.unitRow(r)
			ok := true
			for d := 0; d < dim; d++ {
				if f := float64(v[d]); math.IsNaN(f) || math.IsInf(f, 0) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
			validRows++
			for d := 0; d < dim; d++ {
				cen[d] += float64(v[d])
			}
		}
		c32 := make([]float32, dim)
		for d := range cen {
			c32[d] = float32(cen[d] / float64(max(validRows, 1)))
		}
		var err error
		if q, err = NewQuantizer(dim, seed, c32); err != nil {
			return nil, err
		}
	}
	hp.Q = q
	hp.cw = q.CodeWords()
	hp.codes = make([]uint64, n*hp.cw)
	hp.sumLvl = make([]float32, n)
	hp.invCorr = make([]float32, n)
	hp.sqNorm = make([]float32, n)
	o := make([]float32, q.PadDim)
	tmp := make([]float32, dim)
	for r, i := range rows {
		e := &entries[i]
		dst := hp.codes[r*hp.cw : (r+1)*hp.cw]
		if !rebuiltQ && e.Code != nil && len(e.Code.Planes) == hp.cw {
			copy(dst, e.Code.Planes)
			hp.sumLvl[r], hp.invCorr[r], hp.sqNorm[r] = e.Code.SumLvl, e.Code.InvCorr, e.Code.SqNorm
			continue
		}
		v := hp.unitRow(r)
		for d := 0; d < dim; d++ {
			tmp[d] = v[d] - q.Centroid[d]
		}
		q.rotate(o, tmp)
		c := q.encodeRotated(o, dst)
		hp.sumLvl[r], hp.invCorr[r], hp.sqNorm[r] = c.SumLvl, c.InvCorr, c.SqNorm
		hp.Encoded++
	}
	hp.computeNoiseFloors()
	return hp, nil
}

func entryDim(e *Entry) int {
	if len(e.SQ8) > 0 {
		return len(e.SQ8)
	}
	return len(e.Vec)
}

// EncodeUnit encodes the unit-normalized form of v (the representation used by
// the hot plane), so persisted codes and in-RAM codes are interchangeable.
func (q *Quantizer) EncodeUnit(v []float32) Code {
	u := unit(v)
	return q.Encode(u)
}

func unit(v []float32) []float32 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if s == 0 {
		return out
	}
	inv := float32(1 / math.Sqrt(s))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

// unitRow decodes row r into a fresh unit-norm float32 vector.
func (hp *HotPlane) unitRow(r int) []float32 {
	out := make([]float32, hp.Dim)
	hp.VectorInto(out, r)
	return out
}

// VectorInto writes the unit-normalized decoded vector of row r into dst.
func (hp *HotPlane) VectorInto(dst []float32, r int) {
	codes := hp.sq8[r*hp.Dim : (r+1)*hp.Dim]
	nrm := hp.norm[r]
	if nrm == 0 {
		for i := range dst[:hp.Dim] {
			dst[i] = 0
		}
		return
	}
	f := hp.scale[r] / nrm
	for i, c := range codes {
		dst[i] = float32(c) * f
	}
}

// Vector returns the unit-normalized decoded vector of row r.
func (hp *HotPlane) Vector(r int) []float32 { return hp.unitRow(r) }

// RowOf returns the row of a chunk id.
func (hp *HotPlane) RowOf(chunkID int64) (int32, bool) {
	if hp == nil {
		return 0, false
	}
	r, ok := hp.byChunk[chunkID]
	return r, ok
}

// Cosine returns the exact SQ8 cosine between row r and q (q need not be unit).
func (hp *HotPlane) Cosine(r int, q []float32) float32 {
	if hp.norm[r] == 0 || len(q) != hp.Dim {
		return 0
	}
	var qn float64
	for _, x := range q {
		qn += float64(x) * float64(x)
	}
	if qn == 0 {
		return 0
	}
	return DotSQ8(hp.sq8[r*hp.Dim:(r+1)*hp.Dim], hp.scale[r], q) / (hp.norm[r] * float32(math.Sqrt(qn)))
}

// NoiseFloor returns the empirical cosine noise floor (mu_rand + 2*sigma_rand)
// of a vault, or ok=false when the vault has fewer than NoiseFloorMinChunks rows.
func (hp *HotPlane) NoiseFloor(vault string) (float32, bool) {
	if hp == nil {
		return 0, false
	}
	v, ok := hp.noise[vault]
	return v, ok
}

// NoiseStats returns (mu_rand, sigma_rand) for a vault when available.
func (hp *HotPlane) NoiseStats(vault string) (float32, float32, bool) {
	if hp == nil {
		return 0, 0, false
	}
	s, ok := hp.stats[vault]
	return s[0], s[1], ok
}

func (hp *HotPlane) computeNoiseFloors() {
	perVault := map[uint16][]int{}
	for r := 0; r < hp.N; r++ {
		if hp.Flags[r]&FlagSuperseded != 0 {
			continue
		}
		perVault[hp.VaultIdx[r]] = append(perVault[hp.VaultIdx[r]], r)
	}
	for vi, rows := range perVault {
		if len(rows) < NoiseFloorMinChunks {
			continue
		}
		name := hp.Vaults[vi]
		h := fnv.New64a()
		_, _ = h.Write([]byte(name))
		rng := splitmix64(h.Sum64())
		var sims []float64
		for attempts := 0; len(sims) < NoiseFloorPairs && attempts < NoiseFloorPairs*20; attempts++ {
			a := rows[rng.next()%uint64(len(rows))]
			b := rows[rng.next()%uint64(len(rows))]
			if a == b || hp.DocIDs[a] == hp.DocIDs[b] || hp.norm[a] == 0 || hp.norm[b] == 0 {
				continue
			}
			sim := float64(hp.pairCos(a, b))
			if math.IsNaN(sim) || math.IsInf(sim, 0) {
				continue
			}
			sims = append(sims, sim)
		}
		if len(sims) < 10 {
			continue
		}
		var mu, ss float64
		for _, s := range sims {
			mu += s
		}
		mu /= float64(len(sims))
		for _, s := range sims {
			ss += (s - mu) * (s - mu)
		}
		sigma := math.Sqrt(ss / float64(len(sims)))
		nf := mu + 2*sigma
		if math.IsNaN(nf) || math.IsInf(nf, 0) {
			continue
		}
		hp.noise[name] = float32(nf)
		hp.stats[name] = [2]float32{float32(mu), float32(sigma)}
	}
}

func (hp *HotPlane) pairCos(a, b int) float32 {
	ca := hp.sq8[a*hp.Dim : (a+1)*hp.Dim]
	cb := hp.sq8[b*hp.Dim : (b+1)*hp.Dim]
	var s int64
	for i := range ca {
		s += int64(ca[i]) * int64(cb[i])
	}
	if hp.norm[a] == 0 || hp.norm[b] == 0 {
		return 0
	}
	return float32((float64(s) * (float64(hp.scale[a]) / float64(hp.norm[a]))) * (float64(hp.scale[b]) / float64(hp.norm[b])))
}

// Filter restricts a search. VaultAllowed is indexed by vault position (nil = all);
// ExcludeFlags drops rows having any of these flags.
type Filter struct {
	VaultAllowed []bool
	ExcludeFlags uint8
}

// VaultMask builds a VaultAllowed mask from vault names.
func (hp *HotPlane) VaultMask(names []string) []bool {
	if hp == nil {
		return nil
	}
	m := make([]bool, len(hp.Vaults))
	for _, n := range names {
		if i, ok := hp.vaultPos[n]; ok {
			m[i] = true
		}
	}
	return m
}

func (f *Filter) allows(hp *HotPlane, r int) bool {
	if f == nil {
		return true
	}
	if f.ExcludeFlags != 0 && hp.Flags[r]&f.ExcludeFlags != 0 {
		return false
	}
	if f.VaultAllowed != nil {
		vi := hp.VaultIdx[r]
		if int(vi) >= len(f.VaultAllowed) || !f.VaultAllowed[vi] {
			return false
		}
	}
	return true
}

type candHeap []Candidate

func (h candHeap) Len() int           { return len(h) }
func (h candHeap) Less(i, j int) bool { return h[i].Score < h[j].Score }
func (h candHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *candHeap) Push(x any)        { *h = append(*h, x.(Candidate)) }
func (h *candHeap) Pop() any          { o := *h; n := len(o); x := o[n-1]; *h = o[:n-1]; return x }

// Search returns the top-k rows by Extended RaBitQ estimated inner product with q
// (q should be unit-norm), sorted descending. When the filtered plane has <= k
// rows every row is returned (exact rescoring then sees everything).
func (hp *HotPlane) Search(q []float32, k int, f *Filter) []Candidate {
	if hp == nil || hp.N == 0 || len(q) != hp.Dim || k <= 0 {
		return nil
	}
	qq := hp.Q.NewQuery()
	qq.Prepare(unit(q))
	h := make(candHeap, 0, k+1)
	for r := 0; r < hp.N; r++ {
		if !f.allows(hp, r) {
			continue
		}
		s := qq.Score(hp.codes[r*hp.cw:(r+1)*hp.cw], hp.sumLvl[r], hp.invCorr[r])
		if len(h) < k {
			heap.Push(&h, Candidate{Row: int32(r), ChunkID: hp.ChunkIDs[r], Score: s})
		} else if s > h[0].Score {
			h[0] = Candidate{Row: int32(r), ChunkID: hp.ChunkIDs[r], Score: s}
			heap.Fix(&h, 0)
		}
	}
	out := []Candidate(h)
	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// Rescore replaces candidate scores with exact SQ8 cosine against q and re-sorts.
func (hp *HotPlane) Rescore(q []float32, cands []Candidate) []Candidate {
	for i := range cands {
		cands[i].Score = hp.Cosine(int(cands[i].Row), q)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Score > cands[j].Score })
	return cands
}

// ExactSearch scans every allowed row with exact SQ8 cosine (reference / tiny planes).
func (hp *HotPlane) ExactSearch(q []float32, k int, f *Filter) []Candidate {
	if hp == nil || hp.N == 0 || len(q) != hp.Dim || k <= 0 {
		return nil
	}
	var out []Candidate
	for r := 0; r < hp.N; r++ {
		if f.allows(hp, r) {
			out = append(out, Candidate{Row: int32(r), ChunkID: hp.ChunkIDs[r], Score: hp.Cosine(r, q)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > k {
		out = out[:k]
	}
	return out
}

// CodeOf returns the encoded code of row r (copy), for persistence.
func (hp *HotPlane) CodeOf(r int) Code {
	p := make([]uint64, hp.cw)
	copy(p, hp.codes[r*hp.cw:(r+1)*hp.cw])
	return Code{Planes: p, SqNorm: hp.sqNorm[r], SumLvl: hp.sumLvl[r], InvCorr: hp.invCorr[r]}
}
