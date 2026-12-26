package photometa

import "io"

const (
	// blockSize is that of the frames of an encrypted library, which are
	// decrypted whole for every read.
	blockSize   = 64 << 10
	cacheBlocks = 8
)

// blockCache keeps the last few blocks of a source, because the cleaners read a
// few bytes here and there. It is not safe for concurrent use.
type blockCache struct {
	src    io.ReaderAt
	size   int64
	blocks [cacheBlocks]cachedBlock
	clock  int64
	// budget is how many more bytes may be fetched, so that lists of places far
	// apart cannot have the file read again and again. A View has no limit.
	budget    int64
	unlimited bool
}

type cachedBlock struct {
	index, used int64
	data        []byte
}

func newBlockCache(src io.ReaderAt, size int64) *blockCache {
	return &blockCache{src: src, size: size, budget: 8*size + 16<<20}
}

// ReadAt implements io.ReaderAt.
func (c *blockCache) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) && off >= 0 && off < c.size {
		var got int
		var err error
		if at := off % blockSize; at == 0 && len(p)-n >= blockSize {
			whole := int64(len(p)-n) / blockSize * blockSize
			got, err = c.fetch(p[n:n+int(min(whole, c.size-off))], off)
		} else {
			var data []byte
			if data, err = c.block(off / blockSize); err == nil {
				got = copy(p[n:], data[at:])
			}
		}
		n, off = n+got, off+int64(got)
		if err != nil {
			return n, err
		}
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (c *blockCache) block(index int64) ([]byte, error) {
	c.clock++
	oldest := &c.blocks[0]
	for i := range c.blocks {
		b := &c.blocks[i]
		if b.index == index && len(b.data) > 0 {
			b.used = c.clock
			return b.data, nil
		}
		if b.used < oldest.used {
			oldest = b
		}
	}
	size := int(min(blockSize, c.size-index*blockSize))
	data := oldest.data[:0]
	oldest.data = nil // Until it holds the block, it holds nothing.
	if cap(data) < size {
		data = make([]byte, size)
	}
	data = data[:size]
	if _, err := c.fetch(data, index*blockSize); err != nil {
		return nil, err
	}
	*oldest = cachedBlock{index: index, used: c.clock, data: data}
	return data, nil
}

// fetch fills p from the source.
func (c *blockCache) fetch(p []byte, off int64) (int, error) {
	if c.budget -= int64(len(p)); c.budget < 0 && !c.unlimited {
		return 0, unsupported("cleaning it takes too much reading")
	}
	n, err := c.src.ReadAt(p, off)
	if n == len(p) {
		return n, nil
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// view returns the View of what p makes of the source.
func (c *blockCache) view(p *plan) *View {
	c.unlimited = true
	return newView(c, p)
}
