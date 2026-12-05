/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sidecar

import (
	"time"

	"github.com/Chaguar/committer/utils"
	"github.com/Chaguar/committer/utils/monitoring"
)

// txSegments times sampled transactions through the sidecar. See eval/commit-latency-breakdown.md.
// The stages before mapping and after commit carry whole blocks, so the TX IDs are kept per block
// for them.
type txSegments struct {
	*monitoring.TxSegments
	// arrival holds when the delivery began verifying each block, until the relay maps it.
	arrival utils.SyncMap[uint64, time.Time]
	// committed holds the sampled TX IDs of each committed block until it is delivered.
	committed utils.SyncMap[uint64, []string]
}

// maxCommittedBlocks bounds committed when no client delivers the blocks.
const maxCommittedBlocks = 1024

// The segments of a sampled transaction's path through the sidecar, in path order. Rows 1 to 3 and
// 25 to 28 of eval/commit-latency-breakdown.md; the round trip spans rows 4 to 24.
var (
	segVerifyAndMap = sidecarSegment("verify-and-map", monitoring.KindWork)
	// segRejected ends the path of a TX rejected on arrival: it skips most of the pipeline, so its
	// time would distort the means of the segments it does pass through.
	segRejected = monitoring.TxSegment{
		Component: namespace, Name: "rejected", Kind: monitoring.KindWork, Final: true,
	}
	segTxSlot               = sidecarSegment("tx-slot", monitoring.KindWait)
	segCoordinatorQueue     = sidecarSegment("coordinator-queue", monitoring.KindWait)
	segCoordinatorRoundTrip = sidecarSegment("coordinator-round-trip", monitoring.KindRoundTrip)
	segBlockWait            = sidecarSegment("block-wait", monitoring.KindWait)
	segLedgerQueue          = sidecarSegment("ledger-queue", monitoring.KindWait)
	segLedgerAppend         = sidecarSegment("ledger-append", monitoring.KindWork)
	segDeliver              = monitoring.TxSegment{
		Component: namespace, Name: "deliver", Kind: monitoring.KindWork, Final: true,
	}
)

// mapped starts a mapped block's sampled transactions at the block's arrival and marks the mapping.
func (s *txSegments) mapped(m *blockMappingResult, mappingStart time.Time) {
	if !s.Enabled() {
		return
	}
	start, ok := s.arrival.LoadAndDelete(m.blockNumber)
	if !ok {
		start = mappingStart
	}
	s.StartTxs(m.block.Txs, start)
	s.StartTxs(m.block.Rejected, start)
	s.MarkTxs(m.block.Txs, segVerifyAndMap)
	s.MarkTxs(m.block.Rejected, segRejected)
}

// completed marks a block's sampled transactions as committed, and keeps their IDs for markBlock.
func (s *txSegments) completed(blk *blockWithStatus) {
	if !s.Enabled() {
		return
	}
	s.MarkTxs(blk.txs, segBlockWait)
	var txIDs []string
	for _, tx := range blk.txs {
		if s.Sampled(tx.Ref.TxId) {
			txIDs = append(txIDs, tx.Ref.TxId)
		}
	}
	if len(txIDs) > 0 {
		s.committed.Store(blk.blockNumber, txIDs)
	}
	if blk.blockNumber >= maxCommittedBlocks {
		s.committed.Delete(blk.blockNumber - maxCommittedBlocks)
	}
}

// markBlock marks the sampled transactions of a committed block. A final segment forgets the block,
// so a second client delivering it does not count it again.
func (s *txSegments) markBlock(blockNumber uint64, seg monitoring.TxSegment) {
	if !s.Enabled() {
		return
	}
	var txIDs []string
	if seg.Final {
		txIDs, _ = s.committed.LoadAndDelete(blockNumber)
	} else {
		txIDs, _ = s.committed.Load(blockNumber)
	}
	for _, txID := range txIDs {
		s.Mark(txID, seg)
	}
}

func sidecarSegment(name, kind string) monitoring.TxSegment {
	return monitoring.TxSegment{Component: namespace, Name: name, Kind: kind}
}
