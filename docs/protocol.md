# OTLP Pull v1

Central calls `Pull` and `ReportResult` on the same Source process. Both are unary RPCs on [`otlppull.v1.OTLPPullService`](../internal/wire/otlp_pull.proto). The payload is a serialized OTLP export request. A standard OTLP client cannot call this service.

## Delivery semantics

With the default queue, upstream success means Source queued the request. Delivery succeeds when the next consumer on Central returns success. That consumer may only have queued the data for later export. The protocol carries no backend receipt, OTLP partial success details or raw consumer errors.

Delivery is best effort. An **attempt** is one exporter push. Its opaque ID identifies the push independently of the queue key or telemetry item. Source keeps active attempts in memory. At most one receiver can claim an attempt. Retries can deliver the same data again under a new ID. Receivers compete for work without ordering or fairness guarantees.

OTLP Pull provides no broker, independent subscriptions, replay or service discovery.

### Successful delivery

With the default queue, the upstream caller receives success on admission. A worker can begin the push independently of that return. The diagram shows a successful exchange with batching disabled.

```mermaid
sequenceDiagram
    box Source Collector
        participant U as Upstream caller
        participant Q as Collector queue
        participant S as Exporter
    end
    box Central Collector
        participant C as Receiver
        participant N as Next consumer
    end
    U->>Q: Offer request
    Q->>Q: Admit request
    par Return to upstream
        Q-->>U: Success (queued)
    and Dispatch request
        Q->>S: Start push
        S->>S: Validate and register attempt
    end
    C->>S: Pull(signal)
    S->>S: Claim attempt
    S-->>C: PullResponse (ID, OTLP payload)
    C->>N: Pass decoded telemetry
    N-->>C: Success
    Note over C,N: Consumer acceptance
    C->>S: ReportResult(ID, ACCEPTED)
    Note over Q,S: Source records ACCEPTED
    par Complete push
        S-->>Q: Success
    and Reply to Central
        S-->>C: ReportResultResponse
    end
```

Queue admission, consumer acceptance and Source recording `ACCEPTED` are distinct boundaries. The consumer can return success before the backend receives or persists the data; the protocol does not confirm backend persistence. Once Source records `ACCEPTED`, the push can finish even if Central never receives the RPC response.

## Pull

1. The exporter validates the request and registers an attempt. The [Source timeout](../exporter/otlppullexporter/README.md#timeouts-and-payload-limits) covers the entire attempt.
2. Central calls `Pull` with `METRICS`, `LOGS` or `TRACES`. Source claims one live, unclaimed attempt for that signal. An unspecified or unknown signal returns `InvalidArgument`.
3. If no attempt is available, Source immediately returns an empty ID and payload. Central waits for the poll interval. An ID with an empty payload represents an empty OTLP request. A nonempty payload without an ID is malformed.
4. Central decodes the payload and passes the request to the next consumer.

## ReportResult

Central chooses a result after validating the payload and, if valid, calling the consumer. The effects below apply only when Source records the result for a live claim.

| Result | Condition | Effect on Source |
| --- | --- | --- |
| `ACCEPTED` | The consumer returned success. | The push succeeds when Source records the result. |
| `PERMANENT` | `consumererror.IsPermanent` returned true for the consumer error, or the payload exceeded the application limit, contained invalid Protobuf or failed UTF-8 validation. | Stop retrying. The queue configuration determines whether the upstream caller sees the error. |
| `RETRYABLE` | The consumer returned any other error. | Retry the entire request if the policy allows. Items already processed can appear again. |

When the Collector fans out a request to multiple consumers, it combines their errors. Central reports one result for the entire attempt. `consumererror.IsPermanent` finds a permanent error anywhere in the combined error, so a mix of permanent and retryable errors yields `PERMANENT`. Once Source records that result, the consumer that failed temporarily gets no retry for this request.

If all reported errors are retryable, Central reports `RETRYABLE`. A retry can deliver the request again to consumers that already accepted it. This best-effort delivery model provides no per-consumer acknowledgements. If Source never records the result, the [timeout and retry rules](#timeouts-and-failures) apply.

Source rejects oversized payloads and invalid UTF-8 as permanent errors before offering them. Central checks the [payload limit](../exporter/otlppullexporter/README.md#timeouts-and-payload-limits) before decoding. A response above the 4 MiB gRPC receive limit can fail at `Pull` before Central can report a result.

Source serializes claims, cancellation and completion. The first valid result for a live claim completes the push and removes the attempt. Later cancellation cannot overwrite it. An unknown result returns `InvalidArgument` without changing the claim. A subsequent valid result for the same attempt ID can still complete the push before the attempt expires or is canceled.

For a valid result, Source returns `NotFound` if the attempt ID is unknown or the attempt is unclaimed, expired or already completed. Source keeps no completion history, so Central cannot tell whether a late report followed expiry or a recorded result.

### Attempt lifecycle

These are logical states. Source tracks active attempts in a map and marks a claim with a flag. A single mutex serializes claims, completion and cancellation. The first valid result, timeout or cancellation fixes the outcome.

```mermaid
stateDiagram-v2
    [*] --> Claimable: Register new ID
    Claimable --> Claimed: First matching Pull
    Claimable --> Removed: Timeout or cancellation
    Claimed --> Removed: Valid ReportResult
    Claimed --> Removed: Timeout or cancellation
    Removed --> [*]
```

Source keeps no history after removal. Ending an attempt leaves the exporter helper to decide what happens to the request.

### Results and retries

One queued request can span several pushes. In this example, batching is off and the first attempt times out. The retry carries the same telemetry under a new ID.

```mermaid
flowchart LR
    subgraph request[One queue request]
        first[First push · ID A] -->|Timeout| policy{Retry allowed?}
        policy -->|Yes, after backoff| second[New push · ID B]
        policy -->|No| stop[Stop retrying]
    end
```

The attempt ID identifies a single push. It cannot track a queue item or telemetry across retries. The exporter helper checks whether retries are enabled and whether the next retry fits within the time limit.

The default queue returns success on admission. With `wait_for_result` enabled or the queue disabled, the caller can observe the final error.

## Timeouts and failures

Central uses a separate [timeout](../receiver/otlppullreceiver/README.md#configuration) for each RPC and the consumer call. Source does not send its deadline to Central. A consumer that succeeds after its timeout can still trigger `ACCEPTED` while Central is running. Source may already have started a retry.

Source's timeout covers one push, not queue residence or retry backoff. In this example, Source's attempt expires while Central is still processing it. Each Central operation has a fresh timeout; the Source deadline does not shorten those windows.

![Conceptual timeline: attempt A expires during Central's consumer call, a retry may start as attempt B, and the late ReportResult for A returns NotFound.](timeouts.svg)

The retry is conditional on the configured policy. If a receiver consumes the retried request, telemetry already processed during attempt A can appear again.

| Event | Effect |
| --- | --- |
| Queue full | Source rejects new requests by default. With `block_on_overflow`, callers wait for space. |
| No receiver, lost Pull response or receiver stops before consumption | The attempt expires. If the retry policy allows, the exporter retries with a new ID. |
| Result never reaches Source | Source can retry after expiry, even if the consumer succeeded. |
| Source records success but the RPC response is lost | Central sees an RPC error. Source keeps the success and skips the retry. |
| Retry disabled or exhausted | The request can remain undelivered. The exporter skips retries that would start after the retry deadline. |
| Source restarts | Active IDs and pending in-memory data disappear. Even with persistent storage, an interruption or storage error during [queue recovery](../exporter/otlppullexporter/README.md#shutdown-and-recovery) can leave an accepted request undelivered. |
| Persistent storage reaches its limit | Dispatch or requeueing can fail, losing accepted requests. See [Persistent queues](../exporter/otlppullexporter/README.md#persistent-queues). |

On shutdown, Central cancels polling and waits for workers. Cancellation can prevent reporting. A consumer that ignores cancellation can delay shutdown past its deadline. Source cancels pending pushes before stopping each signal's helper. The last signal to stop closes the listener.

### Lost report or lost response

Both exchanges start after Central receives attempt A in a Pull response. In both, the consumer succeeds and Central sees an RPC error. The error alone cannot tell Central whether Source recorded `ACCEPTED`.

#### A. Report lost before Source records success

```mermaid
sequenceDiagram
    participant S as Source exporter
    participant C as Central receiver
    participant N as Next consumer
    C->>N: Pass telemetry
    N-->>C: Success
    C-xS: ReportResult(A, ACCEPTED)
    Note over S: No result recorded
    Note over C: RPC error
    S->>S: Attempt A expires
    opt Retry policy allows a new push
        S->>S: Register attempt B
        C->>S: Pull(signal)
        S-->>C: New ID B, same payload
        C->>N: Pass telemetry again
    end
```

#### B. Response lost after Source records success

```mermaid
sequenceDiagram
    participant S as Source exporter
    participant C as Central receiver
    participant N as Next consumer
    C->>N: Pass telemetry
    N-->>C: Success
    C->>S: ReportResult(A, ACCEPTED)
    Note over S: ACCEPTED recorded
    S--xC: ReportResultResponse
    Note over C: RPC error
    Note over S: Push succeeds without retry
```

A lost report can lead to duplicate delivery. Losing only the response leaves the successful push intact. A retry can also overlap a slow consumer if Source times out while Central is still processing the original attempt.

See [wire compatibility](adr/0003-wire-compatibility.md) for versioning and upgrade rules.
