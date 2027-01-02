# Storage layer: progress

<!-- claude-steps: milestone=storage -->

One storage layer that Docktrine uses for its own database, backups and
images, and that apps use for buckets and SQLite. It works on one machine with
outside S3, and grows by adding nodes. The design is in
[blob-storage.md](blob-storage.md), its names, formats and phases in
[blob-storage-details.md](blob-storage-details.md), its screens in
[blob-storage-screens.md](blob-storage-screens.md). One pull request per step, in order,
except that neighbouring steps tagged `parallel` can run at the same time.
Everything here ships in one release.

## Scope

- **In:** one interface over local disk, outside S3 and a built-in cluster;
  encrypted backups off the node; Docktrine's own database streamed off the
  gateway, with a recovery kit; SQLite apps that survive losing their node;
  registry images and PostgreSQL snapshots on the layer; buckets for apps.
  Each in the API, CLI, MCP and UI, with permissions, audit entries, alerts
  and docs.
- **Out:** erasure coding and versioning in the built-in store, block
  storage, POSIX shares, live volumes or PostgreSQL data on the store,
  copying between separate Docktrine installs, static sites
  ([milestone 7](static-hosting.md)), the compute queue
  ([milestone 8](compute-queue.md)).

## Decisions

Change one only with the reason in the notes.

- **Engine: Garage,** chosen by the user on 2027-01-02 after the trial, as
  [recommended](blob-storage.md#findings-and-recommendation). It runs in
  140 MB, keeps taking writes when one of three nodes is gone, and lost nothing
  in the power cuts with `metadata_fsync` and `data_fsync`, which Docktrine
  always sets. This sets aside the design's rule that picked SeaweedFS if
  Garage lost data with snapshots alone.
- **Docktrine never depends on the store** to start or to be repaired. Its
  live database, `secret.key`, `.env`, SSH keys, the WireGuard gateway key and
  the engine's image never exist only in the store.
- **Outside S3 comes first.** Steps 9 to 30 work without a cluster, so a
  problem with the engine can't hold them up.
- **A copy outside the cluster is part of the design.** The UI says plainly
  when there is none. Nothing is called safe unless it was checked.
- **A gate on the gateway holds the outside S3 key.** Nodes get access per
  stream, which the gate can revoke at once; many providers can't. While the
  gateway is down, apps keep running and their streams wait.
- **The old gateway is shut out by new keys.** The keys in the recovery kit
  only get the new gateway in; it then replaces them on every node and raises
  a counter kept with the copy.
- **The recovery kit is encrypted with a passphrase** the user chooses.
- **Registry cleanup waits** for as long as the database can go back in time,
  so a restored database never lists images that are gone.
- **Automatic moves are opt-in per app** and wait as replicas do: lost after 3
  minutes, moved after 5 more.
- **Upgrades move nothing by themselves.** One machine with no cluster keeps
  working as today.
- **The engine stays apart from Docktrine's code.** Its publisher's image,
  unmodified, in its own container, pinned by digest, used only through its S3
  and admin APIs. None of its code is copied, linked to or changed, and its
  image is never shipped in Docktrine's images or registry. Check a client
  library's licence before using it; for Garage's admin API, write a small
  client from its documentation. If any of this can't be kept, stop and ask
  the user.
- **The release is v0.6.0,** tagged by hand after the last step.

## For every step

- Before the pull request: `go vet ./... && go test ./...`; in `wg` or
  `lb/docktrine`, if they changed, their own tests; for the UI, `npm test` and
  `npm run build` in `web`, and Playwright on the changed screens in light,
  dark and phone width.
- Code that keeps, moves or deletes data is also run for real, with a failure
  in the middle: stop it, fill the disk, cut the network. Test what must be
  refused as well as what must work.
- Use throwaway containers and machines only, never the nodes in use or
  production data, even to look. This shell's `DOCKTRINE_API_URL` and
  `DOCKTRINE_API_KEY` point at them, and so do the Docktrine MCP tools: run
  test CLIs with `env -u DOCKTRINE_API_URL -u DOCKTRINE_API_KEY`.
- Outside S3 in tests is a local stand-in. A real provider, or anything that
  costs money, needs the user's yes first.
- Start from the test bed of step 1 (and `lb/bench/failover.sh`). Never run
  systemd in a privileged container. Remove what you started.
- New routes come with their permission, audit entry and API description.
  Words in the UI and docs are plain and ordinary.
- Steps tagged `parallel` share this machine: use ports, container and network
  names, and a data folder with the step's number in them (port 3900 + the
  step for the API, 5100 + the step for Vite, in place of 3999 and 5178), and
  remove only your own.
- The last step of each section also merges `main` into its branch.
- This repository is public: no real server, app or hostname. A weakness in
  Docktrine found on the way goes to the user, not into comments, notes or
  pull requests.

## Trial

- [x] **1. Test bed and failure scripts.** Scripts that start 3 to 5 throwaway nodes, in containers and in virtual machines, and can kill a node, cut its power, fill its disk, slow its link and check every object against a list of checksums. Names, networks and ports take a prefix, so two beds can run side by side. Power cuts use the virtual machines: killing a container keeps what the kernel still holds in memory.
  - **Notes (step 1):**
    - `scripts/storage-bed/bed.sh`; its [README](../../scripts/storage-bed/README.md) says what each failure is and isn't. `PREFIX=storage-<step>` also picks the network, `172.30.<step>.0/24`. Run `selftest` once on a new bed. `down` when done, and `clean` when no other bed is needed.
    - No ports are opened on this machine: nodes have addresses it reaches directly.
    - Decided: `kill` on a virtual machine finishes its writes first, so it means the same as on a container. Only `cut` loses what wasn't synced.
    - A cut keeps what the machine had already sent to its disk, so it doesn't imitate a disk that loses its own cache. Say so in step 2's findings.
    - Trap: Versity Gateway confirms before the data is on the disk: 3,299 of 10,462 confirmed objects were lost in one cut. As the stand-in for outside S3, don't cut its own node.
    - Trap: machines have a second network card, `bed` (10.0.2.15 on all of them), for `on`. Tell engines which address to use (`172.30.…`), or they may pick that one.
    - Step 3: `slow` is for all of a node's traffic. Sites joined by slow links need `tc` filters per address, which isn't built.
    - Five machines and five containers fit at once in 13 GB of free memory. Only tried on arm64.
- [x] **2. Engines: failures.** Garage and SeaweedFS with three copies: memory, a killed node, power cuts during writes (many rounds), a full disk, lost metadata. Garage with automatic metadata snapshots, SeaweedFS with a plan for copies of its file index. Record versions, numbers and every object lost.
  - **Notes (step 2):**
    - Numbers and what Docktrine must do: [blob-storage-trial.md](blob-storage-trial.md). Later trial steps add their section there. `scripts/storage-bed/engines.sh` starts either engine on a bed.
    - **For the user's choice (step 6):** the design's rule doesn't decide. Garage with three copies and snapshots lost all recent objects in 8 of 8 cuts of all nodes; with `metadata_fsync` and `data_fsync`, none in 34 rounds. SeaweedFS as it comes even loses them when one node is cut; with its safe settings, none in 33.
    - Use `safe` in later steps, for both. SeaweedFS's index plan needs 4.60 (bucket owners), which was a day old.
    - Step 3: SeaweedFS with three copies on three nodes takes no writes while one is away, so draining and upgrades need four. Garage hangs for up to 80 s when a node vanishes, and refills a new disk only after 10 minutes: wait for that before judging a drain.
    - Step 4: Garage, safe, took 63 small objects a second. Litestream must try again for longer than 80 s.
    - Step 7: the list of what Garage needs from Docktrine is design input. Its documented LMDB restore starts empty, and `repair blocks` at the wrong time deletes data.
    - Traps: `volume.list` leaves out empty SeaweedFS nodes. Beds fill this machine's disk (4 beds took 35 GB in an hour). `go test ./...` fails here on `TestWriteEveryManifest` when the generated `docs/swagger.yaml` is there; a clean checkout passes.
- [x] **3. Engines: change.** Both again: 3 to 5 nodes while in use, sites joined by slow links, draining a node, an upgrade and going back. Check each limit named in the design against the current official docs and by trying it.
  - **Notes (step 3):**
    - Numbers and what Docktrine must do: [blob-storage-trial.md](blob-storage-trial.md#change-step-3). `engines.sh busy grow|drain|upgrade` tries a change while in use, `bed.sh apart` makes sites with slow links, `engines.sh limits` asks S3 what it has. The limits in the design are updated.
    - **For the user's choice (step 6):** adding, draining and upgrading lost nothing on either. SeaweedFS can't go back a node at a time once a bucket has an owner, which its safe settings need (150 objects hidden until it was on 4.60 again). Garage is slow to move, and lacks versioning, object lock and conditional writes.
    - Step 7: Garage answers `200` to conditional writes and object lock, and ignores both. The gate must refuse them, and no counter or lock may rely on them.
    - Step 7: a Garage node that is removed answers clients `403 No such key` within minutes. Make it a gateway first (`layout assign -g`), and remove it once it is empty. Garage doesn't say when that is, and a few surplus blocks can stay.
    - Steps 4 and 5: Garage moves old objects only 10 minutes after a layout change, so each `grow` or `drain` takes 11 to 21 minutes. Over 50 Mbit/s and 40 ms, a small object takes it 440 ms, SeaweedFS 120 ms. Large files go at half the link's speed on both.
    - Not tried: Garage's way to change the number of copies (deleting `cluster_layout` on all nodes), what SeaweedFS's bucket policies allow, and its erasure coding.
    - Traps: two beds filled this machine's disk to the last byte, and the nodes hung. `busy` and `stock` now stop under 10 GB free; take beds down between tries. Images no container uses vanished from this machine twice: pull them on the nodes (`bed.sh on N docker pull`). Over slow links set `CHECK="-parallel 8 -timeout 60s"`, or good objects count as unreadable.
- [x] **4. Litestream.** Memory, a crash during a write, storage that stops answering (and how the disk fills meanwhile), restore time, how much is lost, several destinations, encryption, and both engines and a stand-in for outside S3.
  - **Notes (step 4):**
    - Numbers and what Docktrine must do: [blob-storage-trial.md](blob-storage-trial.md#litestream-step-4). `scripts/storage-bed/litestream.sh` runs it on node 4 of a bed. The design is updated: the gate, WAL mode, SQLite apps and two open questions.
    - **For the user's choice (step 6):** Litestream works on both. Step 2 was wrong about SeaweedFS: with a node away and room for new volumes, it confirms writes with two copies, and leaves them so until `volume.fix.replication`.
    - Steps 16 and 23: Litestream in its own container, not as a library. If it starts while its storage is away, the `-wal` grows without a limit: start it once the storage answers. It switches a database to WAL by itself.
    - Step 16: Litestream can't encrypt, and the gate only comes in step 24. Step 7 must say what encrypts Docktrine's own stream until then.
    - Step 15: keep `synchronous=FULL`. Catching up can block writes for almost 5 s, which is Docktrine's `busy_timeout`.
    - Steps 20 and 26: watch the `-wal` and `.<file>-litestream` both. The disk needs room for the database twice.
    - Step 24: the gate needs `PutObject`, `GetObject`, `ListObjectsV2` and `DeleteObjects` below one path (large files may add multipart, not seen). One `PUT` a second for each busy database.
    - Step 27: with the storage away, Litestream gives up after 30 s and exits with 1, so 0 means all was sent.
    - Traps: a power cut leaves zero bytes in Docker's own log, and `docker logs` then stops there. `go test ./...` still needs a checkout without `docs/swagger.yaml`.
- [x] **5. pgBackRest, the registry and the network.** pgBackRest and multi-gigabyte image uploads against both engines. Traffic through the WireGuard hub against direct links, with speed, latency and load on the gateway.
  - **Notes (step 5):**
    - Numbers and what Docktrine must do: [blob-storage-trial.md](blob-storage-trial.md#pgbackrest-images-and-the-network-step-5). `large.sh` (PostgreSQL, registry) and `network.sh` (WireGuard, straight or through a gateway) run it. The design is updated: the cluster, the engine, images, snapshots and the open question about the hub.
    - **For the user's choice (step 6):** neither lost anything. SeaweedFS is 1.5 to 7 times as fast with large files, but was killed for memory on 1 GB nodes, all three at once. Garage stayed under 140 MB.
    - Step 41: pgBackRest only speaks TLS and Garage has none: the store needs TLS in front of it, with our own authority in the database's config.
    - Step 31: with the gateway gone, nodes that only meet through it stand still, and even the two others can pause up to a minute. Direct links are what keeps a cluster up. Storage traffic through the gateway needs a speed limit.
    - Step 40: write a layer once under its final name; a copy inside the store costs up to as long again. Remove unfinished uploads ourselves. Step 42: short-lived links work on both; late, Garage answers 400, not 403.
    - Not tried: SeaweedFS with more memory, a slow CPU on the gateway, Docktrine's own agent for these links, the gateway gone with direct links on SeaweedFS.
    - Traps: a disk of this machine that gets full freezes every node without a word. An image layer sent twice is stored once, so a test must send a new one. After a power cut `wg0` is gone. Check SeaweedFS with `CHECK="-parallel 8 -timeout 60s"`, or the check itself kills it.
- [x] **6. Findings, and the user's choice.** Write the findings and a recommendation in the design, and open the pull request with this box unticked: the run stops there. Only once the user's choice is under Decisions does a later session tick it. Never choose for them.
  - **Notes (step 6):**
    - **The user chose Garage** on 2027-01-02; it is under Decisions. The findings are in the design, under [findings and recommendation](blob-storage.md#findings-and-recommendation).
    - Recommending Garage sets aside the design's own rule (SeaweedFS if Garage loses data with snapshots alone).
    - Step 7 starts from the two "What Docktrine must do" lists for it, in steps 2 and 3 of the trial.
    - Nothing new was measured in this step.

## Design

- [x] **7. The full design.** Settle the open questions in the design for the chosen engine: tables, object names, encryption format, the gate, streams, counters, every state of a move and of a gateway rebuild, and what happens when each step is interrupted.
  - **Notes (step 7):**
    - The design in detail is [blob-storage-details.md](blob-storage-details.md): read the sections your step builds. What was tried for it is at the end of the [trial](blob-storage-trial.md#before-building-the-gate-step-7).
    - **Step 16 now builds the gate** in its own container, with encryption, for Docktrine's stream only. Step 24 adds apps, the private network and ending access. Step 16 therefore needs step 11.
    - Changed from the proposals: no agent on nodes. Apps that move by themselves get restart setting `no` and the gateway starts them, as `supervise` in `internal/managed/fence.go` does. `on-failure` starts after a power cut too.
    - Gate: answer `HEAD` with the time from the LTX file, or going back to a moment silently gives the newest. Run Litestream with `retention.enabled: false` and clean up ourselves. Give every restore a time limit.
    - Step 11: the format has a test vector; start with that test.
    - Object names never use database IDs: a restored database hands them out again.
    - Step 19: the new gateway key needs a second port, as nodes that were away still dial the old one. People's devices need a new config.
    - Step 42: images in the cluster aren't encrypted, or nodes couldn't fetch them straight from it. The storage page must say so.
    - Not tried: two WireGuard entrances at once (step 19), links for parts of an upload (step 12), importing Garage keys (step 37).
- [x] **8. Every storage screen, as a whole.** A clickable prototype with made-up data: overview, destinations, backups, Docktrine's own copy, SQLite, cluster, buckets, files. Shared components listed, in light, dark and phone width. The user looks at it before step 14.
  - **Notes (step 8):**
    - **The user hasn't looked at it yet.** Before step 14 they should, and answer the three questions at the end of [the storage screens](blob-storage-screens.md#to-look-at-before-step-14). Step 14 asks, and doesn't choose for them.
    - The prototype is `web/prototypes/storage`: `npx vite build --config prototypes/storage/vite.config.ts` in `web` makes one file to open. The bar at its bottom picks the install.
    - Addresses, words, new shared parts and which step builds what are in blob-storage-screens.md. Parts move to `web/src/lib/components/ui` with the first step that needs them, and are added to `docs/ui.md` then.
    - An app's backups and SQLite are tabs of the app's page, not of Storage, whose lists lead there.
    - Trap: what stands in the corner of a table's card has to be short. A node's name there leaves no room for the row's name on a phone; check width alone and it passes; `check.mjs` now looks for it, in the install "Very long names".
    - Don't write that everything is encrypted: app buckets aren't, and images only in outside S3.
    - Added to the design: the outside copy's settings in `storage_cluster`.
    - The prototype has no permissions of its own, only someone who can look. Each step names them for its routes.

## Storage interface

- [x] **9. Interface and local disk.** One internal interface, with what each use needs (ranges, conditional writes, multipart) stated per backend. One shared test suite, run against local disk first.
  - **Notes (step 9):**
    - `internal/storage`: `Store` says what a backend must do, `uses.go` what each use needs. A backend's test calls `storagetest.Run` with a function that gives an empty store each time; its own tests are only for what is special about it.
    - Step 10: add `Link` and uploads in parts as optional interfaces, like `NewPutter`, with their tests in the suite. They aren't there yet, as nothing could have tested them. `Put` takes any size, so the S3 backend splits large ones itself. `Provides` is the JSON for `provides`; set `PutNew` only from the trial of writing twice.
    - Step 10, easy to miss: `Get` of a part of an empty object is `ErrRange`, and so is an empty part, which S3 has no way to ask for. An unreachable store or a missing bucket must never be `ErrNotFound`.
    - Step 11: an encrypting layer can be a `Store` around another, but sizes in `Stat` and `List` are then the stored ones unless it converts them.
    - Nothing calls `Sweep` yet. Step 12 does, once a day, with a day ago. Nothing makes `about.json` either: step 12 or 14 writes it and looks for it, as an unmounted disk's empty directory looks like an empty store.
    - `List` on a disk reads a whole directory for each page of 1,000. Fine for the layout as designed; don't put hundreds of thousands of files in one directory.
    - Tried on three machines: 12 power cuts and 5 kills during writes lost none of the confirmed objects, while files written without syncing lost some in every cut that had them. `objects put -disk` on the test bed does it again.
    - Trap: `go test ./internal/exclusions` fails where the generated `docs/swagger.yaml` is. It isn't in the repository, so CI passes.
- [x] **10. Outside S3.** The second backend, with its credentials encrypted, a check when it's added of what the provider supports, and the shared suite against stand-ins. <!-- step: parallel -->
  - **Notes (step 10):**
    - `storage.NewS3(place, keys, provides)` is the backend (`s3.go`, `s3_client.go`, `s3_sign.go`), a client of our own on the standard library. `S3.Try` finds out what a bucket can do (`s3_try.go`). `internal/storage/destinations` has `AddS3` (checks, tries, encrypts the keys, saves), `Check` and `Open`; the table is `storage_destinations`. Nothing calls them yet.
    - `Linker` and `Uploader` (`extras.go`) are optional, like `NewPutter`, and in the suite. Step 12: `NewUpload`, a `LinkPart` for each part, then `Parts` to compare with what the helper says it sent, then `Finish`. `Encrypted` passes neither on, so use the store below it with sealed data. All parts but the last need the same size.
    - Step 14: still to do are changing a destination's keys, removing one, and states while adding (`AddS3` takes 2 to 10 s, about 15 s more on a bucket with locks, up to 3 minutes). `InvalidError` is what someone typed; other errors are the provider's, in words for people. Step 13: `Open` only knows `s3`; `server_id` becomes NULL when the node is deleted.
    - **Names have at most 400 characters now** (were 1,024): Garage with LMDB takes 479 and answers 503 to more. Steps 44 to 47: an app's own file names can hit that in a bucket of the cluster, so say so in the docs.
    - A destination has to be HTTPS; `NewS3` itself also takes HTTP, for the cluster. Link-local and metadata addresses are refused.
    - What `Try` didn't see is refused by the client (`PutNew`, `Link`), even where the server says yes. Garage: no `PutNew`, versions or locks, as the trial said.
    - Trap: Versity Gateway, killed while it puts an upload together, answers 200 to the second try and has no object. `finish` now looks for the object after a second try. The gate (16) and anything else that retries S3 by itself needs the same.
    - Trap: SeaweedFS makes a bucket that isn't there when a key with all rights writes to it, so a typo in the bucket's name isn't noticed there.
    - On a bucket that keeps versions, `Delete` only hides objects and the space stays used. Nobody is told yet: step 14 could, from `provides.versions`.
    - Tests: `storagetest.NewS3`/`NewSecureS3` is an S3 server in memory that can fail and lie, for later steps too. `scripts/storage-bed/s3.sh` runs the suite on three real servers in a minute; `objects put -outside` on the test bed uses this client. Amazon and other real providers weren't tried.
    - Fixed in step 9's disk store: `Put` failed when its directory was deleted at that moment, again and again.
- [x] **11. Encryption and integrity.** Data is encrypted before it leaves a node, in pieces so ranges still work. Checksums when writing and reading; a changed, shortened or swapped object is refused. <!-- step: parallel -->
  - **Notes (step 11):**
    - `storage.NewEncrypted(store, installUID, keys)` is a `Store` around any other (`internal/storage/encrypted.go`, format in `format.go`). Names stay the full ones, and must start with the install's ID. `about.json` and images in the cluster go to the store below it. It passes the shared suite and the design's vector.
    - **Keep what `PutStored` returns** (`Stored`: name, size, SHA-256, as stored) and read with `GetStored`. Plain `Get` can't tell an older object put back under the same name, and needs one more request for each part, to see that the object wasn't cut. `Check(ctx, store below, stored)` needs no key: for step 43 and for checks after writing.
    - `Get` refuses damage in the first piece at once, and later damage while reading. Whoever passes the data on must break off the connection then, never end it normally (gate, registry).
    - `Stat` and `List` give the data's size, unchecked, and -1 in a listing for what isn't encrypted (`about.json`): don't add that up.
    - Step 12: for the helper, `Key.ForObject(name without the install)` gives an `ObjectKey`, which goes as JSON, and `ObjectKey.Seal(reader)` encrypts without knowing the size before; `Stored` at its end has size and checksum. **One ObjectKey for one try only:** different data under the same one breaks AES-GCM. Opening with an ObjectKey isn't there; step 13 needs it only if the node decrypts itself.
    - Keys: table `storage_keys`, `storagekeys.Load` and `Add` (`internal/storage/storagekeys`, apart so the helper needs no database). Nothing makes a key yet. A new one waits until `db.UseStorageKey`, by the design only once a kit holds it, but kits come in step 17 and step 12 needs a key: step 12 has to decide how the first one starts.
    - Comparing a checksum right after writing is left to the S3 backend, as only S3 can answer with one: step 10's `Put` should let the server check what it got (signed SHA-256 of the payload or a checksum header), part by part.
    - Trap: `io.ReadFull` says `ErrUnexpectedEOF` both for the end of the data and for a broken connection. `Sealer` has its own loop, or half a backup would be sealed as a whole one. The same goes for any code that packs a stream.
    - Tried for real on a disk with `objects put -disk … -encrypt`: 8 kills in mid-write, a full disk, damage by hand. No network in between yet (no S3 backend on this branch), and no new power cuts, as syncing is the disk's and didn't change.
- [x] **12. Volume backups on the interface.** Backups can go to a destination as well as, or in place of, the app's own node. Retention per destination; an interrupted one is never listed as good. Existing backups still restore.
  - **Notes (step 12):**
    - `internal/deploy/backupcopies.go` has copies in destinations, `backup.go` decides where a backup goes. The node's side is `docktrine-wg send`, a mode of the agent's image as it's on nodes already; both ends are in `internal/storage/sending`.
    - **Nobody can turn it on yet:** step 14 calls `db.SetDefaultBackupPlaces` and `SetBackupPlaces` (an empty destination is the app's own node). The list of backups has `copies` already, and the status `elsewhere` means good, but not on the node. Still to do there: the Backups tab's first lines (how many, where), an alert when only a copy fails, choosing the place to restore from, docs for people.
    - **The first storage key is used at once** (`storagekeys.LoadForWriting`), without a kit, or backups couldn't start. Until step 17's kit holds it, copies are lost with the gateway: steps 14 and 17 have to say so.
    - Also new: an app that a backup had stopped starts again after Docktrine was killed (`backups.stopped`).
    - Step 13: `Restore` still works on the backup's own node only; `fetchBackup` gives checked archives on whatever node `cli` is. Docktrine decrypts and passes them on. A node's disk isn't an `Uploader` and `Put` wants the size first, so `sending.Receive` refuses it: know the size from the archive, or add uploads in parts.
    - A copy only becomes good from `running`, and only failed ones are cleaned up. Two Docktrines on one database once deleted a good copy's objects; keep those conditions in `changeCopy`.
    - A failed copy isn't tried again by itself; the next backup makes a new one. Places taken off the list keep what they have.
    - Step 14: removing a destination needs its copies and `storage_uses` rows gone first (foreign keys).
    - Trap: this machine's firewall drops what containers send to the host, so links failed silently and all went through Docktrine. `scripts/storage-bed/backups.sh` runs the test in a container for that, and checks which way the data went.
    - Tried with Versity Gateway over HTTPS: kill -9 while sending, a cut network, a full disk on the node, and backups of the release before in both directions. Not with a second node or over the private network.
- [x] **13. Restore on another node.** Restore an environment's backup on a different node when its own is gone. Two nodes can each hold a copy of the other's backups, without a cluster.
  - **Notes (step 13):**
    - `internal/deploy/restore.go` restores, also on another node; `nodedisk.go` beside it has a node's disk as a destination, of the kind `node`. The protocol is in `internal/storage/nodedisk`, and runs on the node as `docktrine-wg disk`.
    - **Open destinations with `Deployer.openStore`, try them with `CheckDestination`**: `destinations.Open` and `Check` only know S3, as they have no connection to nodes.
    - Step 14: `AddNodeDisk` has no route yet; it lets Docktrine write to a directory of the node, so it needs a permission for the node. `node` is in the API and in MCP's `restore_backup`, but not in the UI. There are no CLI commands for backups at all. `RestoreResult.node` and `message` say what to show.
    - `placesFrom`, not `BackupPlaces`, says where an app's backups go: its own node's disk counts as the node. Both nodes' disks as everyone's places is how two nodes keep each other's.
    - Without `node`, a restore goes to where the environment is now. It was the backup's node before, which is wrong after a move.
    - **Step 29:** a node that was away starts the old containers again, and nothing stops them yet; the answer and the docs say so. A restore is to write a `storage_kept` row with `why` restored. `stopOld` and `keepStopped` do it for a node that answers.
    - `storage.Streamer` takes an object without its size or parts. `Disk` has it, so a cluster or gateway disk can get backups the same way.
    - Trap: Docker copies a container's two outputs separately, so data can arrive before the line that announces it, and then both sides wait. The helper sends data only once it's told to. It hung about every third run, and never in tests without Docker.
    - Not done: Docktrine killed in the middle of a restore leaves volumes half filled, as before; restoring again replaces them. Only tried with Docker in Docker over TCP, not over SSH or with a power cut. `scripts/storage-bed/restore.sh` runs it all in 2 minutes.
- [ ] **14. Destinations and backups for people.** API, CLI, MCP and UI: destinations, where each app's backups are, how old the newest restorable one is, a plain warning when no copy is off the node, and alerts when a backup fails or is late.
  - **Not done: the screens wait for the user.** They haven't answered the three questions in [the storage screens](blob-storage-screens.md#to-look-at-before-step-14), nor said that the prototype is good (its pull request was merged by the run). Write their answers there, build the screens, then tick this.
  - **Notes (step 14, all but the screens):**
    - Done: API (`handlers/storage.go`), CLI (`docktrine storage`, `docktrine backups`), MCP, alerts, permissions `storage.view` and `storage.manage`, docs. `deploy/backupstate.go` works out what is said of an app's backups, for every surface: the screens should show its `state` and `warnings`, not work them out again.
    - New, as "late" means nothing without it: a backup every day, per app and off by default (`deploy/backupdaily.go`), as in the prototype.
    - For the screens: `GET /storage/destinations`, `GET /storage/backups`, and `state` and `destinations` in an app's list of backups. `own-node` is the app's own node everywhere, so no destination can have that name. Times are UTC.
    - Differs from the prototype: a node's disk can't be changed, only removed and added again; a folder that is added again isn't found again; no size of what Docktrine doesn't know, no free space of a node's disk, and no "If you lose…" from the server yet (question 2).
    - A stack from Git is only in the overview once it has a backup: its volumes aren't known before.
    - Step 17: `destinationKeyNote` tells people to copy `data/` elsewhere. Change it when the kit holds the key.
    - Trap: new routes that take URLs or keys go under `lb.OwnContentPaths`, or Docktrine's own firewall refuses them.

## Docktrine's own database

- [ ] **15. WAL mode.** Every program that opens `docktrine.db` uses the same settings. Test locking under load, checkpoints, a crash, an upgrade, the installer's tar of `data/`, and going back to the previous release with and without its backup.
- [ ] **16. Streaming off the gateway.** `docktrine.db` streams to outside S3 or a store on other nodes, encrypted by the [gate](blob-storage-details.md#the-gate), which starts here with this one stream. The gateway's own disk never counts as the copy. Docktrine still starts when the destination doesn't answer. <!-- step: parallel -->
- [ ] **17. Recovery kit.** One encrypted file with `secret.key`, `.env`, SSH keys, the registry token key, the WireGuard gateway key and how to reach the copy. Downloaded by an admin after confirming; a reminder when what's in it has changed since. <!-- step: parallel -->
- [ ] **18. Restore with one command.** The installer takes the kit on a new machine and restores the latest version, or an earlier moment, without a running Docktrine. It checks the copy before starting. Nodes reconnect and running apps are left alone.
- [ ] **19. Shutting out the old gateway.** After a restore, new WireGuard and SSH keys on every node (the gateway's key can't be rotated today), the counter raised, and nodes that were away switched before use. Test the old gateway coming back with and without access to the copy.
- [ ] **20. Alerts and age of the copy.** An alert when streaming stops or falls behind, the time of the newest restorable version, and a warning when there is no copy or no current kit. <!-- step: parallel -->
- [ ] **21. Scheduled test restore.** On a schedule, restore the copy to a temporary place, run SQLite's integrity check, compare it with the live database, and record the result. A failure alerts. <!-- step: parallel -->
- [ ] **22. Docktrine's copy for people.** Its screen, CLI and MCP tools: set up, status, download the kit, test now, and the steps to recover. Docs for the day the gateway is lost.

## SQLite apps

- [ ] **23. A setting in `docktrine.yaml`.** It names one or more database files; Litestream runs beside the app, whose image isn't changed. File owners and permissions, previews, rollbacks and destroying the app are covered.
- [ ] **24. The gate.** Streams go through the gateway, which holds the destination's key. Access is per stream and limited to its own objects, and revoking it takes effect on requests in progress. The gate going away and coming back loses nothing.
- [ ] **25. Restore an app's database.** To the latest version or an earlier moment, into the app or as a copy to look at. What was there is kept until the user confirms. <!-- step: parallel -->
- [ ] **26. Warnings and alerts.** Alert when a stream falls behind or uses too much disk. Warn when a file isn't in WAL mode, or the volume holds other files that aren't covered, and offer timed copies for those (a bucket too, from step 45). <!-- step: parallel -->
- [ ] **27. Planned move.** Move an app between healthy nodes without losing a write: stop, send the last changes, check, restore, start, switch traffic. Any failure goes back to the old node.
- [ ] **28. Automatic move.** Opt-in per app, when its node is lost. Access is revoked first, then a new stream starts from the last good version. If it can't be revoked, nothing moves and an alert says so. Shows how much was lost at most.
- [ ] **29. The node that returns.** Its old copy is stopped before anything else, also after a reboot while the gateway is away. What it wrote after the cut is kept for the user to look at. Test a dead node, and one that was only cut off.
- [ ] **30. SQLite for people.** Screens, CLI and MCP: stream status, restore, move, automatic moves, and writes kept from an old copy. Docs say honestly that the last moments can be lost.

## The cluster

- [ ] **31. Direct links between storage nodes.** WireGuard straight between nodes that can reach each other, and through the gateway when they can't, switching by itself. The isolation rules still hold, tested with what must be refused. <!-- step: parallel -->
- [ ] **32. Create a cluster.** Three or more nodes the user picks, each with a disk or directory, a limit and a site, and three copies. Checks before starting; fewer than three is refused, with the alternatives named. The engine's image by digest, from its publisher. <!-- step: parallel -->
- [ ] **33. The cluster as a backend.** The cluster uses the direct links of step 31. The shared suite passes against it, also with one node down.
- [ ] **34. Metadata snapshots.** Automatic on every node, checked, with a tested restore, and an alert when they stop. <!-- step: parallel -->
- [ ] **35. Add, drain and replace nodes.** While in use. A node is only let go once its data has three copies elsewhere. An interrupted change continues or goes back. <!-- step: parallel -->
- [ ] **36. Health.** Scrub and repair, which data is at risk and why, and days until full per node and site. Alerts for each, and writes stop before a disk is full. <!-- step: parallel -->
- [ ] **37. The outside copy.** Everything in the cluster is copied continuously to outside S3 or another store, and deleted files are kept there for a set time. Restore a whole cluster or one bucket from it. The lag is shown. <!-- step: parallel -->
- [ ] **38. Engine upgrades.** One node at a time, each healthy before the next, with a way back, or a clear no where the engine has none.
- [ ] **39. The cluster for people.** Screens, CLI and MCP for steps 31 to 38, with a plain warning when there is no outside copy.

## What moves onto it

- [ ] **40. Registry images on the interface.** Blobs go through the interface, local disk staying the default. Large uploads continue after an interruption. Cleanup waits for as long as the database can be restored. <!-- step: parallel -->
- [ ] **41. PostgreSQL snapshots.** The store as a built-in target in place of typed-in S3 settings. Refused, or clearly warned about, when the only copy would be on the database's own node. <!-- step: parallel -->
- [ ] **42. Pulls straight from the store.** Access is checked first, then the node gets a short-lived link. Without a reachable store, a deploy uses images already on the nodes and says clearly when it can't.
- [ ] **43. Moving between backends.** Backups, images and streams move from any backend to another while in use. The old copy is removed only after every object was compared. Can be stopped, continued and undone.

## Storage for apps

- [ ] **44. Buckets and keys.** Keys with read or write rights per bucket, quotas and expiry rules. A bucket with files in it isn't deleted without confirming.
- [ ] **45. Linking.** A bucket linked to an app, with a key of its own as a secret, the way databases are linked. Outside S3 links the same way. Before linking, show what each supports. <!-- step: parallel -->
- [ ] **46. Browse files.** List, upload, download and delete, with large files and many files, in the API and UI. A file from a bucket can't run script on Docktrine's own address. <!-- step: parallel -->
- [ ] **47. Public buckets.** A hostname with TLS through the load balancer, read only, with the firewall and rate limits. Going back to private takes effect at once. <!-- step: parallel -->
- [ ] **48. Buckets for people.** The remaining screens, CLI and MCP tools, and a guide: S3-compatible, without versioning, object lock, bucket policies and ACLs, or conditional writes where the engine lacks them.

## Finish

- [ ] **49. The screens as one piece.** One pass over every storage screen against the prototype and `docs/ui.md`: same words, same components, empty and failing states, light, dark and phone width.
- [ ] **50. Docs.** A storage guide from one machine to many, what each setup survives, recovery by hand, and the engine's name, licence and source, also on the storage page.
- [ ] **51. Rehearsal: gateway and SQLite node.** Destroy the gateway and rebuild it from the kit and the stream: apps, secrets, nodes and images work. Kill a node running a SQLite app, let it move, bring the node back: nothing corrupted or served twice. Write down times and data loss.
- [ ] **52. Rehearsal: storage node and whole cluster.** Kill a storage node during writes, replace it and check every object. Then lose the whole cluster and restore it from the outside copy. Write down times and data loss.
- [ ] **53. Rehearsal: upgrade and back.** An install of the previous release upgrades, moves its backups and images, and goes back. Write down times and data loss, the changelog entry, and what is left for the user to do by hand.
