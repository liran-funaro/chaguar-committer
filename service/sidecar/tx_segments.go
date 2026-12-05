/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package sidecar

import (
	"github.com/Chaguar/committer/utils/monitoring"
)

// txSegments times sampled transactions through the sidecar. See eval/commit-latency-breakdown.md.
type txSegments struct {
	*monitoring.TxSegments
}

// The segments of a sampled transaction's path through the sidecar, in path order.
var segBlockWait = monitoring.TxSegment{
	Component: "sidecar", Name: "block-wait", Kind: monitoring.KindWait, Final: true,
}
