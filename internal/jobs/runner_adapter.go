package jobs

// This file is the single place where the real synchronization body is plugged in
// once the sync slice (W9) lands. It is intentionally empty: keeping the seam in one
// file means the rest of the job domain never changes when the body arrives.
//
// Today the scheduler uses UnimplementedRunner (runner.go), which fails every run
// with ErrSyncNotImplemented, so a scheduled or manual run always records an
// explicit failure instead of a fabricated success.
//
// When W9 is ready, add here (and only here):
//
//	// NewSyncRunner returns the production SyncRunner built from the sync engine.
//	func NewSyncRunner(deps SyncDeps) SyncRunner { return syncing.NewRunner(deps...) }
//
// and switch cmd/opensync to pass it in scheduler.Options{Runner: ...}. Do NOT import
// the sync package from this file before it exists: no placeholder import is kept
// here on purpose, so this package has no dependency on a package that is not yet in
// the tree.
//
// What the adapter must guarantee (from the contract in runner.go):
//   - Run never opens a database write transaction; it writes progress only through
//     Ticket.Report, which is one small transaction per delivered file.
//   - Run returns promptly when ctx is cancelled, leaving the files already delivered
//     in Result.Items so the task records a partial result.
//   - A scan result is committed only together with the identity captured at start
//     (Ticket.Identity), so a job edited mid-run cannot corrupt the snapshot.
//   - Result.SourceScanComplete / FullScan / Moved drive whether the source snapshot,
//     fullScanTime and move-mode verification are advanced.
