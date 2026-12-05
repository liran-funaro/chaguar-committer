/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package verifier

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Chaguar/committer/utils/monitoring"
	"github.com/Chaguar/committer/utils/serve"
)

const namespace = "verifier_server"

// The segments of a sampled transaction's path through the verifier, in path order. Rows 10 to 12
// of eval/commit-latency-breakdown.md; the output queue splits row 12's hold from its network time.
var (
	segInputQueue  = verifierSegment("input-queue", monitoring.KindWait)
	segVerify      = verifierSegment("verify", monitoring.KindWork)
	segBatchCutoff = verifierSegment("batch-cutoff", monitoring.KindWait)
	segOutputQueue = monitoring.TxSegment{
		Component: "verifier", Name: "output-queue", Kind: monitoring.KindWait, Final: true,
	}
)

type metrics struct {
	*monitoring.Provider
	verifierServerTxs *monitoring.ThroughputMetrics
	serverMetrics     *serve.ServerMetrics
	activeRequests    prometheus.Gauge
	txSegments        *monitoring.TxSegments
}

func newMonitoring(txSampleEvery uint64) *metrics {
	p := monitoring.NewProvider()
	return &metrics{
		Provider:   p,
		txSegments: monitoring.NewTxSegments(p, txSampleEvery),
		verifierServerTxs: monitoring.NewThroughputMetrics(p, monitoring.MetricsParameters{
			Namespace: namespace,
			Subsystem: "tx",
		}),
		serverMetrics: serve.NewServerMetrics(p, monitoring.MetricsParameters{
			Namespace: namespace,
			Subsystem: "grpc",
		}),
		activeRequests: p.NewGauge(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: "parallel_executor",
			Name:      "active_requests",
			Help:      "The total number of active requests",
		}),
	}
}

func verifierSegment(name, kind string) monitoring.TxSegment {
	return monitoring.TxSegment{Component: "verifier", Name: name, Kind: kind}
}
