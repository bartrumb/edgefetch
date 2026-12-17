package dsl

import (
	"bytes"
	"container/list"
	"encoding/json"
	"sync"
	"sync/atomic"
	"unsafe"
)

// DefaultLazySpecCacheCapacity bounds how many raw-backed specs stay decoded at once.
// A decoded spec averages ~34 KiB of Go heap (~11x its JSON); 64 entries keep the cache
// near 2 MiB however many `dsl: 2` routes the embedded manifest bundle carries.
const DefaultLazySpecCacheCapacity = 64

// LazySpec holds a `dslV2` spec as its JSON bytes and decodes it on first use.
//
// Decoding every embedded `dslV2` spec eagerly (276 specs, 860 KB of JSON in v2.8.46) cost ~9 MiB of
// retained heap on the first manifest lookup in the WASM reactor, where linear memory never shrinks.
// A LazySpec keeps only the raw JSON and decodes on demand into
// a small process-wide LRU, so the footprint stays flat as adapters migrate to DSL v2.
//
// UnmarshalJSON only copies the bytes: callers that decode untrusted manifests must call
// Validate (extract.MaterializeDSLV2Specs) straight after decoding to keep decode errors eager.
// A LazySpec is immutable once decoded or constructed and safe for concurrent use.
type LazySpec struct {
	raw    []byte // canonical JSON; nil for a pinned spec built by NewLazySpec
	pinned *Spec  // set by NewLazySpec; never evicted

	// authored makes MarshalJSON emit raw as recorded (see AsAuthored).
	authored bool

	// Guarded by lazySpecCache.mu.
	decoded *Spec
	elem    *list.Element

	screenOnce sync.Once
	screen     *Spec // see RejectsPage; nil when only the full spec can decide
}

// AsAuthored returns a copy of a raw-backed spec whose MarshalJSON emits the recorded JSON instead of re-encoding the
// decoded spec. Decoding merges P10 `defaults` into the spec body, every `variants[].extract` and the `fallback`, so a
// re-encoded spec carries one copy of `defaults` per branch (transitland-gtfs: 10 KB authored, 62 KB re-encoded).
// Decoding the authored JSON resolves the same `defaults` again, so the copy validates and runs identically. Only the
// WASM validate_manifest reply uses it; pack signing and every other encoder keep the decoded form. A nil or pinned
// spec is returned unchanged. l must already have passed Validate.
func (l *LazySpec) AsAuthored() *LazySpec {
	if l == nil || l.pinned != nil || l.raw == nil {
		return l
	}
	return &LazySpec{raw: l.raw, authored: true}
}

// NewLazySpec wraps an already decoded spec. The spec stays resident (it has no bytes to re-decode from).
func NewLazySpec(s Spec) *LazySpec {
	return &LazySpec{pinned: &s}
}

// sharedRaw is the buffer UnmarshalSharingRaw decodes; nil otherwise.
var sharedRaw atomic.Pointer[[]byte]

// UnmarshalSharingRaw is json.Unmarshal for a buffer that nobody changes afterwards: every LazySpec in v points into
// data instead of copying its JSON. The embedded bundle is almost all specs, so copies would hold it in memory twice.
func UnmarshalSharingRaw(data []byte, v any) error {
	sharedRaw.Store(&data)
	defer sharedRaw.Store(nil)
	return json.Unmarshal(data, v)
}

// isPartOf reports whether b is a subslice of buf. Only addresses tell: the decoder may cut the capacity of the slices
// it hands out. Both slices are live here, so the addresses are comparable.
func isPartOf(b, buf []byte) bool {
	if len(b) == 0 || len(buf) == 0 {
		return false
	}
	start, at := uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&b[0]))
	return at >= start && at-start <= uintptr(len(buf)) && uintptr(len(b)) <= uintptr(len(buf))-(at-start)
}

// UnmarshalJSON records the spec's JSON without decoding it: a copy, or the bytes themselves in UnmarshalSharingRaw.
func (l *LazySpec) UnmarshalJSON(b []byte) error {
	if buf := sharedRaw.Load(); buf != nil && isPartOf(b, *buf) {
		*l = LazySpec{raw: b[:len(b):len(b)]}
		return nil
	}
	*l = LazySpec{raw: bytes.Clone(b)}
	return nil
}

// MarshalJSON encodes the decoded spec, exactly as a `*Spec` field did before. A spec from AsAuthored emits its
// recorded JSON instead.
func (l *LazySpec) MarshalJSON() ([]byte, error) {
	if l != nil && l.authored {
		return l.raw, nil
	}
	s, err := l.Get()
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// Validate decodes the spec (caching it) and reports the error Spec.UnmarshalJSON returns.
func (l *LazySpec) Validate() error {
	_, err := l.Get()
	return err
}

// Spec returns the decoded spec, or nil when its JSON does not decode. Raw-backed specs reach
// runtime callers only after Validate (untrusted input) or the embedded-bundle decode test.
func (l *LazySpec) Spec() *Spec {
	s, err := l.Get()
	if err != nil {
		return nil
	}
	return s
}

// Get returns the decoded spec. The result is shared and must be treated as read-only.
func (l *LazySpec) Get() (*Spec, error) {
	if l == nil {
		return nil, nil
	}
	if l.pinned != nil {
		return l.pinned, nil
	}
	return lazySpecCache.get(l)
}

type lazySpecLRU struct {
	mu       sync.Mutex
	capacity int
	order    *list.List // front = most recently used; values are *LazySpec
	decodes  uint64
}

var lazySpecCache = &lazySpecLRU{capacity: DefaultLazySpecCacheCapacity, order: list.New()}

func (c *lazySpecLRU) get(l *LazySpec) (*Spec, error) {
	c.mu.Lock()
	if l.decoded != nil {
		c.order.MoveToFront(l.elem)
		s := l.decoded
		c.mu.Unlock()
		return s, nil
	}
	c.decodes++
	c.mu.Unlock()

	s := new(Spec)
	if err := s.UnmarshalJSON(l.raw); err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if l.decoded != nil { // another goroutine decoded it meanwhile
		c.order.MoveToFront(l.elem)
		return l.decoded, nil
	}
	l.decoded = s
	l.elem = c.order.PushFront(l)
	for c.order.Len() > c.capacity {
		back := c.order.Back()
		ev := back.Value.(*LazySpec)
		c.order.Remove(back)
		ev.decoded, ev.elem = nil, nil
	}
	return s, nil
}

// LazySpecCacheStats reports the number of decoded specs held and the total decodes so far.
func LazySpecCacheStats() (resident int, decodes uint64) {
	lazySpecCache.mu.Lock()
	defer lazySpecCache.mu.Unlock()
	return lazySpecCache.order.Len(), lazySpecCache.decodes
}

// SetLazySpecCacheCapacity changes the LRU bound (minimum 1), evicting as needed, and returns the old bound.
func SetLazySpecCacheCapacity(n int) int {
	if n < 1 {
		n = 1
	}
	c := lazySpecCache
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.capacity
	c.capacity = n
	for c.order.Len() > c.capacity {
		back := c.order.Back()
		ev := back.Value.(*LazySpec)
		c.order.Remove(back)
		ev.decoded, ev.elem = nil, nil
	}
	return old
}
