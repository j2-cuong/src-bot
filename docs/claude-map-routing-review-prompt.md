# Claude Review Prompt: Exact Map Export and Captain-Follow Routing

You are a senior reverse-engineering, binary-format and pathfinding reviewer. Perform a read-only review of the current map extraction and routing work. Do not modify files unless the user explicitly asks after receiving the review.

## Why this work exists

The product goal is reliable team-captain following:

1. On the same map, the bot must find a short valid route to the captain without crossing full or triangular collision barriers.
2. When the captain changes map, the bot must detect it, check/request/use Càn Khôn Phù when necessary, enter the captain's exact map ID, and then resume local routing.
3. The retained faction maps are required because some activities need the character to travel to its faction leader to register.
4. This is production routing infrastructure, not a two-map demo or a map viewer.

## Repository and evidence

- Repository: `D:\Soucre\dev_kiemthe\src-bot`
- User selection: `D:\Soucre\dev_kiemthe\src-bot\map.txt`
- Clean export: `D:\Soucre\dev_kiemthe\src-bot\build\map-assets-extracted`
- Extractor: `D:\Soucre\dev_kiemthe\src-bot\bot-platform\tools\mapextract\extract-map-paks.ps1`
- Native-path validator: `D:\Soucre\dev_kiemthe\src-bot\bot-platform\tools\nativepathcheck\main.go`
- Exact selected IDs: `D:\Soucre\dev_kiemthe\src-bot\build\map-assets-extracted\manifest\selected-map-ids.tsv`
- Selected resources: `D:\Soucre\dev_kiemthe\src-bot\build\map-assets-extracted\manifest\selected-resources.csv`
- Validation report: `D:\Soucre\dev_kiemthe\src-bot\build\map-assets-extracted\manifest\native-path-validation.json`
- Extraction summary: `D:\Soucre\dev_kiemthe\src-bot\build\map-assets-extracted\manifest\extraction-summary.json`
- Official server map list: `D:\Soucre\dev_kiemthe\Sever\Gameserver\setting\map\maplist.txt`
- Server PAK: `D:\Soucre\dev_kiemthe\Sever\Gameserver\pak\map_publish_s.pak`
- Client PAK: `D:\Soucre\dev_kiemthe\Client\pak\map_publish_c.pak`
- Original behavior specification: `D:\Soucre\dev_kiemthe\src-bot\old_src`
- Current map runtime: `D:\Soucre\dev_kiemthe\src-bot\bot-platform\bot-runtime\mapdata`
- Current movement/follow logic: `D:\Soucre\dev_kiemthe\src-bot\bot-platform\bot-runtime\botbehavior\mover.go`
- Current DB builder: `D:\Soucre\dev_kiemthe\src-bot\bot-platform\tools\mapgraph`

Start with `git status` and `git diff`. The worktree contains unrelated in-progress changes, so review only relevant files and do not recommend reverting other work.

## Mandatory selection invariants

The export is intentionally not the whole official map list.

- Final scope: exactly `667` authorized map IDs backed by `171` unique physical resources.
- Selection rule: exact IDs from `map.txt` plus all official `MapType=faction` rows.
- Faction coverage: IDs `9-22` and `224`; ID `224` was already selected by `map.txt`.
- `manifest\selected-map-ids.tsv` is authoritative for allowed map IDs.
- Physical assets may be deduplicated by resource, but resource deduplication must never authorize another map ID.
- Special invariant: resource `linanfu` contains only map ID `29`, name `Lâm An Phủ`, `InfoFile=linanfu`, `MapType=city`.
- The same physical `linanfu` resource is also referenced by IDs `480,481,482,484,486,488,490,491,492,811`; all of those must remain excluded.
- IDs `166` (`blank`) and `173` (`wulinleitai`) remain valid because they are independently selected resources, not extra `linanfu` aliases.

Independently recompute the counts and invariants from `selected-map-ids.tsv` and the official map list. Treat any mismatch as a blocking defect.

## Clean-export contract

The final export should contain only:

- `server\map_publish\<resource>.wor`
- `server\map_publish\<resource>\...\*_region_s.dat`
- `client-named\map_publish\<resource>\path.txt`
- the concise README and manifests needed to prove selection, integrity and validation

It must not contain raw anonymous client extraction, client `.wor` duplicates, runtime DLLs, smoke-test directories, legacy full-map reports, obsolete documentation or unselected resources.

Expected inventory:

- `171` client `path.txt` files, all valid
- `171` server `.wor` files
- `69,929` server `*_region_s.dat` files
- `58,948,608` decoded cells
- `20,310,543` walkable cells
- `64,292` bus points
- `37,201,944` next-hop entries
- selection-manifest SHA-256 `c45f1a9330af2e528196bc423396183027ee9b585fd79c32a767413dad753060`

Verify these values from the files rather than trusting this prompt.

## Native `path.txt` format to verify

`path.txt` is little-endian binary:

1. `RECT`: four `int32` values `{left, top, right, bottom}`, inclusive region bounds.
2. Grid dimensions: `width=(right-left+1)*16`, `height=(bottom-top+1)*32`, flattened x-major as `index=x*height+y`.
3. Variable-length signed `int16` RLE until exactly `width*height` cells are decoded:
   - negative value: skip `-value` blocked cells;
   - non-negative value: one walkable cell, `busID1Based=value>>4`, `factor=32+(value&0x0f)`.
4. Bus vectors: signed `int16 N`, followed by `N` X values and `N` Y values in local cell coordinates.
5. Minimum-route table: `int32 edgeN`, which must equal `N`, followed by `N*N` signed `int16` next-hop values in row-major order.
6. Exact EOF.

The native file does not serialize direct bus-edge geometry or direct edge costs. Do not approve a design that invents a generic Euclidean bus-edge graph from this data.

## Original source to compare

Review the actual implementation, not only comments in the new Go code:

- Native graph loading: `old_src/gameworld/coregroup/framework/ksubworld.cpp`, around `KSubWorld::LoadMap`
- Cell RLE and complete native graph loading: `old_src/gameworld/coregroup/extension/pathfinder/kpathfinder.cpp`, especially the loaders around lines `705` and `1129`
- Runtime macro/local routing: `kpathfinder.cpp`, around line `979`
- Next-hop serialization: `kpathfinder.cpp`, around lines `1827` and `1851`
- Coarse A* loading: `old_src/gameworld/coregroup/extension/pathfinder/kjxpathfinder.cpp`, around line `99`
- Exact collision shapes: `old_src/gameworld/coregroup/framework/kregion.cpp`, around lines `729` and `783`
- Local obstacle avoidance: `old_src/gameworld/coregroup/framework/knpcfindpath.cpp`
- Server movement checks and `MAX_MOVE_DIS`: `old_src/gameworld/coregroup/framework/knpc.cpp`, around lines `4300` and `4354`

Confirm or reject these working assumptions with code evidence:

- One logic cell is `32x32` MPS; one region is `16x32` cells (`512x1024` MPS).
- Collision shapes are full, LT, RT, LB and RB; triangular cells are not equivalent to fully blocked cells.
- Coarse A* may treat shapes `2-5` as traversable, while precise segment/collision checks determine the usable half.
- Diagonal movement must not cut blocked corners.
- A movement request is limited by `MAX_MOVE_DIS=5000` per axis.
- The client uses the next-hop table to choose the next bus region, then performs local grid search from the exact position to that bus/target.

## High-risk defects to inspect first

1. `bot-platform/tools/mapgraph/main.go` currently filters `-only` by resource name and then iterates every official row. Because eleven official IDs share resource `linanfu`, this can silently re-add the ten excluded IDs. The persistent format needs a graph/blob keyed by physical resource plus a separate exact `map_id -> resource` whitelist.
2. `bot-platform/bot-runtime/mapdata/maplist.go` currently parses ID, name, resource and type but drops `InfoFile`. Preserve `InfoFile`; do not assume it is always identical to the resource or irrelevant to distinguishing map definitions.
3. The current sparse graph builder appears to sample cells, retain a largest component and create line-of-sight edges. Compare that model against the original next-hop-plus-local-search algorithm before deciding whether it can be repaired.
4. Check triangular collision handling, nearest-node visibility, start/end attachment, final-leg validation, corner cutting and narrow-corridor loss.
5. Check cross-map routing boundaries: exact destination map ID, stale captain state, item acquisition/use, transfer confirmation and resumption of same-map routing.

## Review tasks

1. Audit the extractor: PAK index/header handling, absolute offsets, compression flags, fragmented entries, filename hashing, x86 ABI/calling convention, decoded sizes, CRC/SHA verification, selection filtering and atomic replacement.
2. Prove that only the `667` authorized IDs and `171` resources are represented, including all faction maps and only ID `29` for `linanfu`.
3. Audit the clean-export inventory and identify any missing, duplicate, stale or unnecessary files.
4. Validate the Go native-path parser against the original C++ signed RLE, x-major indexing, bus IDs, factors, vector bounds, next-hop semantics and exact EOF.
5. Recommend a persistent DB schema that deduplicates physical data without broadening the map-ID whitelist. Prefer storing the validated native payload/derived data by resource and exact map metadata in a separate mapping table unless evidence supports another design.
6. Specify the runtime route algorithm that best matches the original client: exact current point, local search, next bus chosen by native table, repeated local segments, precise target attachment and replanning.
7. Specify how `*_region_s.dat` should validate or repair local segments using full and triangular collision shapes.
8. Verify coordinate conversion among map ID, resource, region, cell, offsets and MPS, including whether points refer to cell origin or center.
9. Verify movement protocol constraints and captain-follow state transitions for same-map and cross-map cases.
10. Compare the recommended design with current `GraphProvider`, `NearestNode`, `FindPath`, `Mover.GoTo` and mapgraph builder APIs. State clearly what should be replaced versus retained.
11. Propose deterministic tests covering maps `4` and `24`, at least one faction map, `linanfu` ID `29`, rejection of another `linanfu` ID, and a complex triangular-collision/narrow-corridor map.

## Required response

Return findings first, ordered by severity, with exact file and line references. Then provide:

1. Selection and extraction verdict.
2. Native-format/parser verdict.
3. Clean-export verdict.
4. Recommended DB schema.
5. Recommended same-map and cross-map routing flow.
6. Minimal implementation sequence separating extraction, DB generation, runtime routing and movement protocol.
7. Tests required before enabling captain-follow broadly.

Be skeptical and evidence-driven. Label unproved claims as assumptions and say exactly how to verify them.
