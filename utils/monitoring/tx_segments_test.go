/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package monitoring

import (
	"fmt"
	"hash/fnv"
	"testing"
	"time"

	"github.com/Chaguar/common/api/committerpb"
	"github.com/prometheus/client_golang/prometheus"
	promgo "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

var (
	testSeg      = TxSegment{Component: "c", Name: "s", Kind: KindWait}
	testFinalSeg = TxSegment{Component: "c", Name: "end", Kind: KindWork, Final: true}
)

func TestTxSegmentsSampled(t *testing.T) {
	t.Parallel()
	for _, every := range []uint64{1, 7, 1000} {
		t.Run(fmt.Sprintf("every=%d", every), func(t *testing.T) {
			t.Parallel()
			s := NewTxSegments(NewProvider(), every)
			sampled := 0
			for i := range 10_000 {
				txID := fmt.Sprintf("tx-%d", i)
				h := fnv.New64a()
				_, _ = h.Write([]byte(txID))
				require.Equal(t, h.Sum64()%every == 0, s.Sampled(txID), txID)
				if s.Sampled(txID) {
					sampled++
				}
			}
			require.InDelta(t, 10_000/float64(every), sampled, 10_000/float64(every)*0.2+1)
		})
	}

	t.Run("off", func(t *testing.T) {
		t.Parallel()
		var nilSegments *TxSegments
		for _, s := range []*TxSegments{NewTxSegments(NewProvider(), 0), nilSegments} {
			require.False(t, s.Enabled())
			require.False(t, s.Sampled("tx"))
			s.Start("tx", time.Now())
			s.Mark("tx", testSeg)
		}
	})
}

func TestTxSegmentsMark(t *testing.T) {
	t.Parallel()
	s := NewTxSegments(NewProvider(), 1)

	s.Mark("not started", testSeg)
	requireSegmentCount(t, s, testSeg, 0)

	s.Start("tx", time.Now().Add(-time.Second))
	s.Mark("tx", testSeg)
	requireSegmentCount(t, s, testSeg, 1)
	require.GreaterOrEqual(t, segmentHistogram(t, s, testSeg).GetSampleSum(), 1.0)

	// The second mark measures from the first, not from the start.
	s.Mark("tx", testFinalSeg)
	requireSegmentCount(t, s, testFinalSeg, 1)
	require.Less(t, segmentHistogram(t, s, testFinalSeg).GetSampleSum(), 1.0)

	// A final segment ends the transaction.
	s.Mark("tx", testSeg)
	requireSegmentCount(t, s, testSeg, 1)
}

func TestTxSegmentsBatch(t *testing.T) {
	t.Parallel()
	s := NewTxSegments(NewProvider(), 1)
	txs := []*committerpb.TxStatus{
		{Ref: committerpb.NewTxRef("tx1", 1, 0)},
		{Ref: committerpb.NewTxRef("tx2", 1, 1)},
	}
	s.StartTxs(txs, time.Now())
	s.MarkTxs(txs, testFinalSeg)
	requireSegmentCount(t, s, testFinalSeg, 2)
}

func TestTxSegmentsBound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		fillAge    time.Duration
		newTracked bool
	}{
		{name: "full of live entries drops new ones", fillAge: 0, newTracked: false},
		{name: "full of stale entries sweeps them", fillAge: 2 * staleTxAfter, newTracked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := NewTxSegments(NewProvider(), 1)
			at := time.Now().Add(-tc.fillAge)
			for i := range maxTrackedTxs {
				s.Start(fmt.Sprintf("old-%d", i), at)
			}

			s.Start("new", time.Now())
			s.Mark("new", testSeg)
			expected := 0
			if tc.newTracked {
				expected = 1
			}
			requireSegmentCount(t, s, testSeg, expected)
		})
	}
}

func requireSegmentCount(t *testing.T, s *TxSegments, seg TxSegment, expected int) {
	t.Helper()
	require.Equal(t, uint64(expected), segmentHistogram(t, s, seg).GetSampleCount()) //nolint:gosec // small.
}

func segmentHistogram(t *testing.T, s *TxSegments, seg TxSegment) *promgo.Histogram {
	t.Helper()
	h, ok := s.seconds.WithLabelValues(seg.Component, seg.Name, seg.Kind).(prometheus.Metric)
	require.True(t, ok)
	m := &promgo.Metric{}
	require.NoError(t, h.Write(m))
	return m.GetHistogram()
}
