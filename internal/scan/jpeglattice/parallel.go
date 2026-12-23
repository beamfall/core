// Beamfall additions to the modified image/jpeg decoder in this package.
// decodeMCUs is derived from processSOS in the Go standard library's
// image/jpeg; that code's copyright and BSD-style license are in LICENSE in
// this directory.

package jpeglattice

import (
	"fmt"
	"sync"
)

// parallelScan decodes a sequential, interleaved scan with restart intervals
// by handing contiguous runs of intervals to goroutines. Each interval starts
// with fresh bit-reader, DC and EOB-run state (sections F.2.1.3.1, G.1.2.2),
// so it decodes independently. It only proceeds when the entropy-coded data
// is well formed: every expected RST marker present, in sequence, with no
// fill bytes, and every interval consuming exactly the bytes up to its marker.
// Under those conditions the serial decoder reads identical bytes with
// identical state, so the output is identical; otherwise it reports
// handled=false before touching any state (the serial loop then runs) or an
// error after (the caller falls back to image/jpeg).
func (d *decoder) parallelScan(scan []scanComp, mxx, myy int) (handled bool, err error) {
	if d.bytes.nUnreadable != 0 {
		return false, nil
	}
	data, start := d.bytes.buf[:d.bytes.j], d.bytes.i
	total := mxx * myy
	nSeg := (total + d.ri - 1) / d.ri
	if nSeg < 2 {
		return false, nil
	}

	// Find every RST marker and the marker that ends the scan.
	rst := make([]int, 0, nSeg-1)
	expected := uint8(rst0Marker)
	end := -1
	for p := start; p+1 < len(data); {
		if data[p] != 0xff {
			p++
			continue
		}
		m := data[p+1]
		if m == 0x00 {
			p += 2
			continue
		}
		if rst0Marker <= m && m <= rst7Marker {
			if len(rst) == nSeg-1 || m != expected {
				return false, nil
			}
			rst = append(rst, p)
			expected++
			if expected == rst7Marker+1 {
				expected = rst0Marker
			}
			p += 2
			continue
		}
		end = p
		break
	}
	if end < 0 || len(rst) != nSeg-1 {
		return false, nil
	}
	segStart := func(k int) int {
		if k == 0 {
			return start
		}
		return rst[k-1] + 2
	}
	segTerm := func(k int) int {
		if k == nSeg-1 {
			return end
		}
		return rst[k]
	}

	nw := min(d.workers, nSeg)
	errs := make([]error, nw)
	var lastEOB uint16
	var wg sync.WaitGroup
	for w := 0; w < nw; w++ {
		from, to := w*nSeg/nw, (w+1)*nSeg/nw
		wg.Add(1)
		go func(w, from, to int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errs[w] = fmt.Errorf("%w: panic: %v", errNotHandled, r)
				}
			}()
			wd := *d // shares tables, image and lattice read-only; writes disjoint blocks
			for k := from; k < to; k++ {
				term := segTerm(k)
				wd.bytes.buf, wd.bytes.i, wd.bytes.j = data[:term+2], segStart(k), term+2
				wd.bytes.nUnreadable = 0
				wd.bits = bits{}
				wd.eobRun = 0
				if k == 0 {
					wd.eobRun = d.eobRun // the serial loop does not reset it at a scan's start
				}
				if err := wd.decodeMCUs(scan, mxx, k*d.ri, min((k+1)*d.ri, total)); err != nil {
					errs[w] = fmt.Errorf("%w: restart interval %d: %v", errNotHandled, k, err)
					return
				}
				// The interval must end exactly at its marker, as the serial
				// decoder's readFull of the next two bytes expects.
				if err := wd.readFull(wd.tmp[:2]); err != nil || wd.bytes.i != term+2 {
					errs[w] = fmt.Errorf("%w: restart interval %d does not end at its marker", errNotHandled, k)
					return
				}
			}
			if to == nSeg {
				lastEOB = wd.eobRun
			}
		}(w, from, to)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return true, err
		}
	}
	// Leave the reader where the serial decoder leaves it: at the marker that
	// ends the scan, with no overshoot to undo.
	d.bytes.i, d.bytes.nUnreadable = end, 0
	d.bits = bits{}
	d.eobRun = lastEOB
	if d.parallelHook != nil {
		d.parallelHook()
	}
	return true, nil
}

// decodeMCUs decodes MCUs [from, to) of a sequential interleaved scan. The
// per-block body is processSOS's, with zigStart=0, zigEnd=63, ah=al=0.
func (d *decoder) decodeMCUs(scan []scanComp, mxx, from, to int) error {
	var (
		b  block
		dc [maxComponents]int32
	)
	const zigEnd = int32(blockSize - 1)
	for mcu := from; mcu < to; mcu++ {
		mx, my := mcu%mxx, mcu/mxx
		for i := range scan {
			compIndex := scan[i].compIndex
			hi := d.comp[compIndex].h
			vi := d.comp[compIndex].v
			for j := 0; j < hi*vi; j++ {
				bx := hi*mx + j%hi
				by := vi*my + j/hi
				b = block{}

				zig := int32(1)
				// Decode the DC coefficient, as specified in section F.2.2.1.
				value, err := d.decodeHuffman(&d.huff[dcTable][scan[i].td])
				if err != nil {
					return err
				}
				if value > 16 {
					return UnsupportedError("excessive DC component")
				}
				dcDelta, err := d.receiveExtend(value)
				if err != nil {
					return err
				}
				dc[compIndex] += dcDelta
				b[0] = dc[compIndex]

				if zig <= zigEnd && d.eobRun > 0 {
					d.eobRun--
				} else {
					// Decode the AC coefficients, as specified in section F.2.2.2.
					huff := &d.huff[acTable][scan[i].ta]
					for ; zig <= zigEnd; zig++ {
						value, err := d.decodeHuffman(huff)
						if err != nil {
							return err
						}
						val0 := value >> 4
						val1 := value & 0x0f
						if val1 != 0 {
							zig += int32(val0)
							if zig > zigEnd {
								break
							}
							ac, err := d.receiveExtend(val1)
							if err != nil {
								return err
							}
							b[unzig[zig]] = ac
						} else {
							if val0 != 0x0f {
								d.eobRun = uint16(1 << val0)
								if val0 != 0 {
									bits, err := d.decodeBits(int32(val0))
									if err != nil {
										return err
									}
									d.eobRun |= uint16(bits) //nolint:gosec // as image/jpeg: decodeBits(val0) with val0 <= 14 returns fewer than 16 bits
								}
								d.eobRun--
								break
							}
							zig += 0x0f
						}
					}
				}

				if err := d.reconstructBlock(&b, bx, by, int(compIndex)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
