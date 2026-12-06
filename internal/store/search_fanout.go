package store

import (
	"context"
	"fmt"
	"sync"
)

const searchFanoutConcurrency = 8

// searchPerPlaneBudget preserves the established indexed-search recall window
// for every physical plane while retaining the one global candidate ceiling.
// Sparse planes may leave budget unused; callers can reclaim that quota, but a
// second plane must never silently halve the first pass from 256 to 128.
func searchPerPlaneBudget(perPlane, planes int) int {
	if perPlane <= 0 || planes <= 0 {
		return 0
	}
	if perPlane >= fuzzySearchScanLimit || planes > fuzzySearchScanLimit/perPlane {
		return fuzzySearchScanLimit
	}
	return perPlane * planes
}

// searchPlaneQuery returns the next ordered rows for one already-authorized
// catalog plane. offset is the number of rows this fanout has admitted from
// that plane; limit is charged against the one global candidate budget.
type searchPlanePage[T any] struct {
	Rows    []T
	Scanned int
}

type searchPlaneQuery[T any] func(ctx context.Context, offset, limit int) (searchPlanePage[T], error)

// adaptiveSearchFanout reclaims unused quotas from sparse planes without ever
// admitting more than budget rows. Queries in each round run with bounded
// concurrency and share a cancellation context. keepSaturated may remove a
// saturated plane when its unseen ordered suffix cannot affect the caller's
// result; nil keeps every saturated plane until the budget is consumed.
func adaptiveSearchFanout[T any](ctx context.Context, budget int, queries []searchPlaneQuery[T], keepSaturated func([][]T, []int) []int) ([][]T, error) {
	if len(queries) == 0 || budget <= 0 {
		return make([][]T, len(queries)), nil
	}
	if len(queries) > budget {
		return nil, ValidationError("search spans too many visible catalog partitions")
	}

	rows := make([][]T, len(queries))
	scanned := make([]int, len(queries))
	active := make([]int, len(queries))
	for i := range active {
		active[i] = i
	}
	admitted := 0
	for len(active) > 0 && admitted < budget {
		remaining := budget - admitted
		limits := make([]int, len(active))
		for i := range active {
			limits[i] = searchPartitionWindow(remaining, len(active), i)
		}

		type job struct{ slot, plane int }
		roundCtx, cancel := context.WithCancel(ctx)
		jobs := make(chan job)
		errs := make([]error, len(active))
		chunks := make([]searchPlanePage[T], len(active))
		workers := min(searchFanoutConcurrency, len(active))
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for task := range jobs {
					limit := limits[task.slot]
					chunk, err := queries[task.plane](roundCtx, scanned[task.plane], limit)
					if err == nil && (chunk.Scanned < len(chunk.Rows) || chunk.Scanned > limit) {
						err = fmt.Errorf("search plane %d returned %d rows/%d scanned for limit %d", task.plane, len(chunk.Rows), chunk.Scanned, limit)
					}
					chunks[task.slot], errs[task.slot] = chunk, err
					if err != nil {
						cancel()
					}
				}
			}()
		}
		for slot, plane := range active {
			if roundCtx.Err() != nil {
				break
			}
			jobs <- job{slot: slot, plane: plane}
		}
		close(jobs)
		wg.Wait()
		cancel()
		var canceled error
		for _, err := range errs {
			if err == nil {
				continue
			}
			if err != context.Canceled && err != context.DeadlineExceeded {
				return nil, err
			}
			canceled = err
		}
		if canceled != nil {
			return nil, canceled
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		saturated := make([]int, 0, len(active))
		for slot, plane := range active {
			rows[plane] = append(rows[plane], chunks[slot].Rows...)
			scanned[plane] += chunks[slot].Scanned
			admitted += chunks[slot].Scanned
			if chunks[slot].Scanned == limits[slot] {
				saturated = append(saturated, plane)
			}
		}
		active = saturated
		if keepSaturated != nil && len(active) > 0 && admitted < budget {
			active = keepSaturated(rows, active)
		}
	}
	return rows, nil
}
