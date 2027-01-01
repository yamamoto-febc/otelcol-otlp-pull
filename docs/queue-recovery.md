# Persistent queue recovery in Collector v0.167.0

See [ADR 0001](adr/0001-collector-queue.md) for the queue decision and the [exporter guide](../exporter/otlppullexporter/README.md#persistent-queues) for operational limits.

## Findings from source review

**A restart can lose accepted requests during recovery.** In [exporterhelper v0.167.0](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/exporter/exporterhelper/internal/queue/persistent_queue.go), the helper reads all requests marked as dispatched into memory, then deletes their original records in a separate batch. It decodes and requeues each request individually, writing the new record and updated queue metadata together.

The [file_storage v0.167.0 client](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.167.0/extension/storage/filestorage/client.go) runs one bbolt transaction per batch. If Source stops after the deletion commits, requests whose new records have yet to commit may be lost. This risk follows from source review. The interruption scenario has yet to be reproduced.

- The helper attempts deletion before checking whether the read batch succeeded. On a read error, it warns and skips requeueing the entire batch. If deletion succeeded, the original records are gone.
- On a deletion error, the helper logs at debug level and continues requeueing if the read succeeded.
- The helper warns and skips missing or undecodable records. Only failures in `putInternal` count as requeue errors. If that count is zero, the `Moved items for dispatching back to queue` log reports the original batch size, even if the helper skipped every record.
- If the helper cannot read or decode the queue metadata, it logs an error and starts with empty metadata. These recovery errors do not cause queue startup to fail.

Each requeue writes the new request and the updated write index to storage while the metadata (`qmv0`) still lists the original dispatched indices. The helper clears that list in memory after recovery without a separate write. If deletion failed and the old records survived, a second restart before the next metadata update could requeue a request twice.

The duplication scenario also remains unreproduced.

## Storage capacity experiments

In an earlier Linux test with 4 KiB pages, a 1 MiB logical limit, 128 KiB attributes, one worker and fsync enabled, two of five accepted requests went missing during dispatch. With a restart at the same limit, three of five went missing. Standard OTLP push also lost two of five. Reopening the store without the limit after these losses did not recover those requests. Raising or removing the limit before dispatch and restarting recovered all five in separate runs.

In three earlier macOS arm64 runs with 16 KiB pages and the same limit, attribute size, worker count and fsync setting, all six conditions accepted two requests and rejected the third. Both accepted requests arrived once. Page size and database state differed. Actual disk exhaustion remains untested.

To check these cases on the current revision, run the [capacity tests](../integration/storage_test.go) after `make build`. Record the page size, accepted and rejected counts, missing requests, duplicates and results after reopening. The earlier results describe those test environments.

`OTLP_PULL_COLLECTOR="$PWD/build/otlp-pull-collector" go test -tags=integration -count=3 -v -run '^TestStorage(Limit|AtCapacity)$' ./integration`

## Check the reference build

Run `make build` and inspect `build/go.mod` and `go version -m build/otlp-pull-collector`. Compare the resolved versions with the sources reviewed for [queue recovery](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/exporter/exporterhelper/internal/queue/persistent_queue.go) and the [file_storage client](https://github.com/open-telemetry/opentelemetry-collector-contrib/blob/v0.167.0/extension/storage/filestorage/client.go).

- `go.opentelemetry.io/collector/exporter/exporterhelper` v0.167.0
- `github.com/open-telemetry/opentelemetry-collector-contrib/extension/storage/filestorage` v0.167.0
- `go.etcd.io/bbolt` v1.5.0

The local build uses the replacement in [builder.yaml](../builder.yaml). See the [dependency upgrade checks](../CONTRIBUTING.md#protocol-and-dependency-changes).

## Pending upstream work

After checking for an existing report, raise the deletion order and read error handling with the Collector exporterhelper maintainers. On a failed read, propose retaining both the original records and their dispatched indices. Today `initClient` clears the list even when recovery returns early, so the next metadata write can erase the references needed for another restart. For each successful move, use one batch to write the replacement, delete the original, advance the write index and remove the original index from the dispatched list.

### Characterize recovery

For an upstream characterization test, dispatch two distinct requests and retain the store across restarts. Compare uninterrupted recovery with interruptions immediately after the deletion batch commits and after the first replacement commits. Inject read, deletion and requeue failures separately. Check the old and new keys, `qmv0` and the IDs and duplicate counts after reopening. With `file_storage` and `fsync: true`, use a test hook to stop the process at the transaction boundary. The existing capacity tests do not isolate that point.

### Verify the proposed fix

To test the proposed fix, fail the recovery read and then enqueue a third request to force a metadata write. Verify that `qmv0` still lists both original indices. Restart with reads restored and verify that all three requests can be read exactly once.

## Related tests

- [Collector persistent queue and recovery tests, v0.167.0](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/exporter/exporterhelper/internal/queue/persistent_queue_test.go)
- [Storage capacity tests](../integration/storage_test.go)
