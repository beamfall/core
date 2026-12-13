package cdgrender

import (
	"sync"

	"github.com/tetratelabs/wazero/experimental"
)

// guestMemory backs each presenter instance's linear memory. wazero grows a
// default memory by appending, so every Render allocated about 36 MB of Go
// heap across its growth steps and left it for the collector: at the live
// composed path's rate of about four encodes a second that is the ~150 MB/s
// and ~5 GC/s CORE-3262 saw. Instances here return their buffer, zeroed, to a
// pool when they close, and the next instance starts from it at full size.
var guestMemory = &memoryPool{}

type memoryPool struct{ free sync.Pool }

// Allocate implements experimental.MemoryAllocator.
func (p *memoryPool) Allocate(_, _ uint64) experimental.LinearMemory {
	m := &pooledMemory{pool: p}
	if b, ok := p.free.Get().(*[]byte); ok {
		m.buf = (*b)[:0]
	}
	return m
}

type pooledMemory struct {
	pool *memoryPool
	buf  []byte
}

// Reallocate implements experimental.LinearMemory. Memory only grows, and
// every byte past len(buf) up to cap(buf) is zero: buffers are cleared before
// they return to the pool, and a fresh one comes zeroed from make.
func (m *pooledMemory) Reallocate(size uint64) []byte {
	if size <= uint64(cap(m.buf)) {
		m.buf = m.buf[:size]
		return m.buf
	}
	grown := make([]byte, size)
	copy(grown, m.buf)
	m.buf = grown
	return m.buf
}

// Free implements experimental.LinearMemory.
func (m *pooledMemory) Free() {
	if m.buf == nil {
		return
	}
	clear(m.buf[:cap(m.buf)])
	b := m.buf[:0]
	m.buf = nil
	m.pool.free.Put(&b)
}
