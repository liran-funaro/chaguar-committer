/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package monitoring

import (
	"sync"
	"time"

	"github.com/Chaguar/common/api/committerpb"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Chaguar/committer/utils/monitoring/promutil"
)

// The kinds of time a transaction segment measures. A round trip is a caller's wait for a remote
// service. It contains the callee's own segments, so the network's share is the round trip's mean
// less the callee's segment means, computed in the query. Summing every segment of every component
// counts the callee twice.
const (
	KindWork      = "work"
	KindWait      = "wait"
	KindRoundTrip = "round-trip"
)

const (
	// maxTrackedTxs bounds the checkpoint table. At one TX in a thousand and a second in flight, a
	// million TPS keeps about a thousand entries.
	maxTrackedTxs = 100_000
	// staleTxAfter is the age past which an entry is taken for a transaction that will never come back,
	// such as one lost to a restart. It is far past the histogram's last bucket.
	staleTxAfter = time.Minute

	fnvOffset64 = 14695981039346656037
	fnvPrime64  = 1099511628211
)

type (
	// SamplingConfig is the transaction-sampling setting of a service, read from its monitoring section.
	SamplingConfig struct {
		// TxSampleEvery samples one transaction in N for committer_tx_segment_seconds. Zero turns it off.
		TxSampleEvery uint64 `mapstructure:"tx-sample-every" default:"0"`
	}

	// TxSegment names one checkpoint-to-checkpoint interval of a transaction's path.
	TxSegment struct {
		Component string
		Name      string
		Kind      string
		// Final ends the transaction's path in this process, so its entry is removed.
		Final bool
	}

	// TxSegments times the path of sampled transactions through one process. Each entry holds the
	// time of a transaction's last checkpoint, and each checkpoint observes the time since it.
	// Every process samples the same transactions, so no timestamp crosses the network.
	// A nil *TxSegments is valid and samples nothing.
	TxSegments struct {
		sampleEvery uint64
		seconds     *prometheus.HistogramVec

		mu        sync.Mutex
		last      map[string]time.Time
		lastSweep time.Time
	}

	// TxRefHolder is any per-transaction value that carries its TX reference.
	TxRefHolder interface {
		GetRef() *committerpb.TxRef
	}
)

// NewTxSegments registers committer_tx_segment_seconds and returns a table that samples one
// transaction in sampleEvery. Zero samples nothing.
func NewTxSegments(p *Provider, sampleEvery uint64) *TxSegments {
	return &TxSegments{
		sampleEvery: sampleEvery,
		seconds: p.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "committer",
			Subsystem: "tx",
			Name:      "segment_seconds",
			Help:      "Time a sampled transaction spends in each segment of its path, by component and kind.",
			Buckets:   prometheus.ExponentialBucketsRange(10e-6, 10, 31),
		}, []string{"component", "segment", "kind"}),
		last: make(map[string]time.Time),
	}
}

// Enabled reports whether sampling is on. Batch call sites check it once per batch.
func (s *TxSegments) Enabled() bool {
	return s != nil && s.sampleEvery > 0
}

// Sampled reports whether the transaction is sampled: the unseeded 64-bit FNV-1a hash of its ID is
// zero modulo N. Every process reaches the same decision.
func (s *TxSegments) Sampled(txID string) bool {
	if !s.Enabled() {
		return false
	}
	h := uint64(fnvOffset64)
	for i := range len(txID) {
		h ^= uint64(txID[i])
		h *= fnvPrime64
	}
	return h%s.sampleEvery == 0
}

// Start records the transaction's first checkpoint in this process at the given time. Starting a
// tracked transaction again restarts it. When the table is full, the transaction is not tracked.
func (s *TxSegments) Start(txID string, at time.Time) {
	if !s.Sampled(txID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.last[txID]; !ok && len(s.last) >= maxTrackedTxs && !s.sweep(at) {
		return
	}
	s.last[txID] = at
}

// sweep removes the stale entries, at most once a second, and reports whether there is room.
func (s *TxSegments) sweep(now time.Time) bool {
	if now.Sub(s.lastSweep) < time.Second {
		return false
	}
	s.lastSweep = now
	for txID, t := range s.last {
		if now.Sub(t) > staleTxAfter {
			delete(s.last, txID)
		}
	}
	return len(s.last) < maxTrackedTxs
}

// Mark observes the time since the transaction's last checkpoint as the given segment, and makes now
// its last checkpoint. A transaction that was not started here is ignored.
func (s *TxSegments) Mark(txID string, seg TxSegment) {
	if !s.Sampled(txID) {
		return
	}
	now := time.Now()
	s.mu.Lock()
	last, ok := s.last[txID]
	if ok {
		if seg.Final {
			delete(s.last, txID)
		} else {
			s.last[txID] = now
		}
	}
	s.mu.Unlock()
	if ok {
		promutil.Observe(s.seconds.WithLabelValues(seg.Component, seg.Name, seg.Kind), now.Sub(last))
	}
}

// StartTxs starts every transaction of a batch.
func (s *TxSegments) StartTxs[T TxRefHolder](txs []T, at time.Time) {
	if !s.Enabled() {
		return
	}
	for _, tx := range txs {
		s.Start(tx.GetRef().GetTxId(), at)
	}
}

// MarkTxs marks every transaction of a batch.
func (s *TxSegments) MarkTxs[T TxRefHolder](txs []T, seg TxSegment) {
	if !s.Enabled() {
		return
	}
	for _, tx := range txs {
		s.Mark(tx.GetRef().GetTxId(), seg)
	}
}
