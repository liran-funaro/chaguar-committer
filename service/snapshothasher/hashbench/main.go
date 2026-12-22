/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Command hashbench measures the CPU cost of hashing one table in memory:
// today's single SHA-256 fold against bucketed digests computed by W workers,
// each over a contiguous range of buckets. No database is involved, so it
// isolates hashing from page reads.
//
//	go run ./service/snapshothasher/hashbench
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"runtime"
	"sync"
	"time"
)

const (
	rows    = 8_000_000
	kBits   = 16
	buckets = 1 << kBits
	runs    = 3
)

// rowsOf returns the rows of bucket b: [start(b), start(b+1)).
func rowsOf(b int) (int, int) { return b * rows / buckets, (b + 1) * rows / buckets }

// setKey writes a 32-byte key whose first two bytes are bucket b and whose
// next eight make it unique, so keys ascend in primary-key order.
func setKey(k []byte, b, i int) {
	binary.BigEndian.PutUint16(k[0:2], uint16(b))  //nolint:gosec // b < 2^16.
	binary.BigEndian.PutUint64(k[2:10], uint64(i)) //nolint:gosec // i >= 0.
}

// lp writes len(b) as 8 bytes, then b, as the hasher's row encoding does.
func lp(h hash.Hash, b []byte) {
	var l [8]byte
	binary.BigEndian.PutUint64(l[:], uint64(len(b)))
	h.Write(l[:])
	h.Write(b)
}

// today folds every row of the table into one SHA-256 chain.
func today() []byte {
	h := sha256.New()
	k, v := make([]byte, 32), make([]byte, 40)
	for b := range buckets {
		lo, hi := rowsOf(b)
		for i := lo; i < hi; i++ {
			setKey(k, b, i)
			lp(h, k)
			lp(h, v)
		}
	}
	return h.Sum(nil)
}

// bucketed hashes each bucket on one of `workers` goroutines, then folds the
// bucket digests in bucket order into the table digest.
func bucketed(workers int) []byte {
	digests := make([][sha256.Size]byte, buckets)
	per := (buckets + workers - 1) / workers
	var wg sync.WaitGroup
	for w := range workers {
		first, last := w*per, min((w+1)*per, buckets)
		wg.Go(func() {
			h := sha256.New()
			k, v := make([]byte, 32), make([]byte, 40)
			for b := first; b < last; b++ {
				h.Reset()
				lo, hi := rowsOf(b)
				for i := lo; i < hi; i++ {
					setKey(k, b, i)
					lp(h, k)
					lp(h, v)
				}
				h.Sum(digests[b][:0])
			}
		})
	}
	wg.Wait()
	table := sha256.New()
	var id [2]byte
	for b := range digests {
		binary.BigEndian.PutUint16(id[:], uint16(b)) //nolint:gosec // b < 2^16.
		table.Write(id[:])
		table.Write(digests[b][:])
	}
	return table.Sum(nil)
}

func timeIt(f func() []byte) ([]byte, time.Duration) {
	start := time.Now()
	d := f()
	return d, time.Since(start)
}

func main() {
	fmt.Printf("%d rows, K=%d (%d buckets), %d CPUs, %d runs\n\n", rows, kBits, buckets, runtime.NumCPU(), runs)
	var workerCounts []int
	for w := 1; w <= runtime.NumCPU(); w *= 2 {
		workerCounts = append(workerCounts, w)
	}
	want, _ := timeIt(func() []byte { return bucketed(1) })
	for r := range runs {
		_, base := timeIt(today)
		fmt.Printf("run %d  %-22s %8v  %5.2f M rows/s\n", r+1, "today, one chain", base.Round(time.Millisecond),
			rows/base.Seconds()/1e6)
		for _, w := range workerCounts {
			got, d := timeIt(func() []byte { return bucketed(w) })
			// Self-check: the digest must not depend on the worker count.
			if !bytes.Equal(got, want) {
				panic(fmt.Sprintf("table digest with %d workers differs from 1 worker", w))
			}
			fmt.Printf("run %d  bucketed, %2d workers   %8v  %5.2f M rows/s  %5.2fx today\n", r+1, w,
				d.Round(time.Millisecond), rows/d.Seconds()/1e6, base.Seconds()/d.Seconds())
		}
		fmt.Println()
	}
}
