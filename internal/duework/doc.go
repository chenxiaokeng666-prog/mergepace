// Package duework is the one scheduler every background loop moves onto
// (#4895: safe to run where CPU is given only during requests). A loop
// registers a Job (a name, the repositories it runs for, and its work for
// one repository, which says when that repository is next due, at its own
// pace: Pace); Scheduler.RunDue runs the due (job, repository) pairs, the
// one due longest first, within a time budget. Each pair is a saved row
// (internal/store, due_work) with its last run, next due time and a short
// lease, so a restart resumes from what is saved and two server copies
// never run the same pair at once. Events bring a pair forward
// (Scheduler.Wake); a failing pair backs off for its repository only.
//
// The Mode (MERGEPACE_BACKGROUND: always, the default, or requests) says
// whether loops run on timers or only from requests. Part 2 (#4899)
// wires the scheduler and the mode into the server.
//
// # The timers on main, and what moves them
//
// Loops named in #4895, by the part that puts them on the scheduler:
//   - the replay beat (internal/web/server.go): #4899;
//   - the dispatcher backstop and its launch delays
//     (internal/dispatch/run.go) and the usage timer
//     (internal/dispatch/usage.go): #4900;
//   - the stats worker (internal/stats/worker.go) and the levels recheck
//     (internal/levels/recheck.go): #4901;
//   - the merge check sweeps, recheck and queue room
//     (internal/web/check.go, with the settle loop of checksettle.go
//     that runs them): #4902;
//   - the work hub sweep (internal/web/workhub.go): #4903;
//   - the leader lock checks and handoff poll (internal/web/leader.go),
//     the work copies poll (internal/web/workcopies.go), and the
//     LISTEN/NOTIFY connections they and the waiting-worker offers keep
//     open (store.Listen and its reconnect wait in
//     internal/store/workerstarts.go): #4904, which reads from the
//     database at the start of a tick or request instead;
//   - the minute loop of cmd/mergepace/main.go, and every store.RunAlone
//     loop it starts (organization secrets re-seal, sign-in sweep,
//     project purge, organization deletes, setup checks, merge check
//     sweep, status issues, daily digests, deploy facts, owned key sweep:
//     RunAlone itself is internal/store/looplock.go): #4905, which
//     registers every job and starts no loop in requests mode;
//   - the save, flush and sync loops of cmd/mergepace/persist.go and the
//     route snapshot's timed save (internal/route/savedsnapshot.go):
//     #4906, which saves on change instead;
//   - webhook work done after the reply, and its follow-ups
//     (internal/web/webhook.go afterFunc): #4907, which finishes it inside
//     the request and queues the rest in the database.
//
// Not in a part yet (#4895 names them for the planner's next split):
//   - the deploy pacer and deploy facts (internal/web/deploy.go), the
//     notifications watch (internal/web/notify.go), daily digests
//     (internal/web/digest.go) and status issues
//     (internal/web/statusissue.go);
//   - keeping agent keys fresh between copies (KeepFresh,
//     internal/agenttoken/backend.go) and reading the repository IDs
//     other copies dropped (DropSync, repoid.go of the code host client);
//   - the live cards' coalesced read, started by a visit and run after
//     its reply (internal/web/overview.go liveCache.after), and the
//     call-in saver that runs after a reply (internal/web/callin.go).
//
// Not needed in requests mode, since each is a wait that runs only inside
// a request (or a run it started), never a loop of its own:
//   - waits for a read in flight or a deadline: the saved live cards
//     (internal/web/overview.go, liveSavedTimeout), the shared events read
//     (internal/events/events.go), the rules page (internal/web/rulesprs.go
//     and the rules wait of internal/web/merge.go), a waiting worker's
//     offer (internal/web/cioffer.go);
//   - waits between tries of one call: the integration client's
//     rate-limit wait (internal/integration/client.go), the code host
//     client's (its limit.go) and each code host adapter's under
//     internal/codehost, a merge's retry
//     (internal/web/mergeby.go);
//   - the live page stream's keep-alive beat (internal/web/changed.go),
//     which lives as long as its request;
//   - the slow-migration note (internal/store/store.go), during start-up;
//   - the panic back-off of internal/safe, inside the loop that panicked.
//
// cmd/mergepace/work.go's waits run in the agent's own CLI, not in the
// server.
package duework
