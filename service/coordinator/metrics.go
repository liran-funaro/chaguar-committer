/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package coordinator

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Chaguar/committer/service/coordinator/dependencygraph"
	"github.com/Chaguar/committer/utils/monitoring"
	"github.com/Chaguar/committer/utils/serve"
)

const (
	namespace = "coordinator"

	subsystemGRPC      = "grpc"
	subsystemVCService = "vcservice"
)

// The coordinator's segments of a sampled transaction's path, in path order. Rows 5, 8, 14 and 23 of
// eval/commit-latency-breakdown.md; the dependency graph marks rows 6 and 7. The round trips span
// rows 9 to 13 and 15 to 22.
var (
	segChunk = coordinatorSegment("chunk", monitoring.KindWork)
	// segRejected ends the path of a TX rejected on arrival. It skips the graph and the verifier,
	// so its time would distort the means of the segments it does pass through.
	segRejected = monitoring.TxSegment{
		Component: "coordinator", Name: "rejected", Kind: monitoring.KindWork, Final: true,
	}
	segVerifierQueue     = coordinatorSegment("verifier-queue", monitoring.KindWait)
	segVerifierRoundTrip = coordinatorSegment("verifier-round-trip", monitoring.KindRoundTrip)
	// A TX re-sent after a reconnect marks a resend segment, which counts the retry and closes the
	// lost round trip. Its next queue and round-trip segments then start over from the resend.
	segVerifierResend = coordinatorSegment("verifier-resend", monitoring.KindWait)
	segVCQueue        = coordinatorSegment("validator-committer-queue", monitoring.KindWait)
	segVCRoundTrip    = coordinatorSegment("validator-committer-round-trip", monitoring.KindRoundTrip)
	segVCResend       = coordinatorSegment("validator-committer-resend", monitoring.KindWait)
	segForwardStatus  = monitoring.TxSegment{
		Component: "coordinator", Name: "forward-status", Kind: monitoring.KindWork, Final: true,
	}
)

type (
	perfMetrics struct {
		*monitoring.Provider

		// received and processed transactions
		transactionReceivedTotal  prometheus.Counter
		transactionCommittedTotal *prometheus.CounterVec

		// server-side gRPC connection and RPC-level metrics recorded by the stats handler.
		serverMetrics *serve.ServerMetrics

		// per-service-manager metrics
		verifiers *managerMetrics
		vcs       *managerMetrics

		// The status queue is read by the coordinator itself, so it has no manager to report it.
		// Its saturation is what stalls the idle handshake, see NoPendingTransactionProcessing.
		vcserviceOutputTxStatusBatchQueueSize prometheus.GaugeFunc

		txSegments *monitoring.TxSegments
	}

	// managerMetrics holds the metrics that every service manager reports. Defining them
	// once and instantiating them per manager keeps the two managers from drifting apart.
	managerMetrics struct {
		// connection tracks the connection state to the service endpoints.
		connection *monitoring.ConnectionMetrics
		// processedTotal counts the transactions whose status was received and forwarded.
		processedTotal prometheus.Counter
		// retriedTotal counts the transactions resubmitted after a failure.
		retriedTotal prometheus.Counter
		// inputQueueSize reports the size of the manager's input batch queue.
		inputQueueSize prometheus.GaugeFunc
		// outputQueueSize reports the size of the manager's output batch queue.
		outputQueueSize prometheus.GaugeFunc
	}
)

func newPerformanceMetrics(q *channels, txSampleEvery uint64) *perfMetrics {
	p := monitoring.NewProvider()

	return &perfMetrics{
		Provider:   p,
		txSegments: monitoring.NewTxSegments(p, txSampleEvery),
		transactionReceivedTotal: p.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: subsystemGRPC,
			Name:      "received_transaction_total",
			Help:      "Total number of transactions received by the coordinator service from the client.",
		}),
		transactionCommittedTotal: p.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Subsystem: subsystemGRPC,
			Name:      "committed_transaction_total",
			Help:      "Total number of transactions committed status sent by the coordinator service to the client.",
		}, []string{"status"}),
		serverMetrics: serve.NewServerMetrics(p, monitoring.MetricsParameters{
			Namespace: namespace,
			Subsystem: subsystemGRPC,
		}),
		verifiers: newManagerMetrics(p, monitoring.MetricsParameters{
			Namespace: namespace,
			Subsystem: "verifier",
		}, q.depGraphToSigVerifierFreeTxs, q.sigVerifierToVCServiceValidatedTxs),
		vcs: newManagerMetrics(p, monitoring.MetricsParameters{
			Namespace: namespace,
			Subsystem: subsystemVCService,
		}, q.sigVerifierToVCServiceValidatedTxs, q.vcServiceToDepGraphValidatedTxs),
		vcserviceOutputTxStatusBatchQueueSize: p.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: namespace,
			Subsystem: subsystemVCService,
			Name:      "output_tx_status_batch_queue_size",
			Help: "Size of the output transaction status batch queue of " +
				"the validation and committer service manager.",
		}, func() float64 {
			return float64(q.vcServiceToCoordinatorTxStatus.len())
		}),
	}
}

// newManagerMetrics creates the metric set of a single service manager. The namespace and
// subsystem identify which manager reports them, and the two queues are reported on scrape.
func newManagerMetrics(
	p *monitoring.Provider,
	params monitoring.MetricsParameters,
	inputQueue <-chan dependencygraph.TxNodeBatch,
	outputQueue chan<- dependencygraph.TxNodeBatch,
) *managerMetrics {
	return &managerMetrics{
		connection: monitoring.NewConnectionMetrics(p, params),
		processedTotal: p.NewCounter(prometheus.CounterOpts{
			Namespace: params.Namespace,
			Subsystem: params.Subsystem,
			Name:      "transaction_processed_total",
			Help:      "Total number of transactions processed by the manager.",
		}),
		retriedTotal: p.NewCounter(prometheus.CounterOpts{
			Namespace: params.Namespace,
			Subsystem: params.Subsystem,
			Name:      "transaction_retried_total",
			Help:      "Total number of transactions retried by the manager.",
		}),
		inputQueueSize: p.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: params.Namespace,
			Subsystem: params.Subsystem,
			Name:      "input_batch_queue_size",
			Help:      "Size of the input batch queue of the manager.",
		}, func() float64 {
			return float64(len(inputQueue))
		}),
		outputQueueSize: p.NewGaugeFunc(prometheus.GaugeOpts{
			Namespace: params.Namespace,
			Subsystem: params.Subsystem,
			Name:      "output_batch_queue_size",
			Help:      "Size of the output batch queue of the manager.",
		}, func() float64 {
			return float64(len(outputQueue))
		}),
	}
}

func coordinatorSegment(name, kind string) monitoring.TxSegment {
	return monitoring.TxSegment{Component: "coordinator", Name: name, Kind: kind}
}
