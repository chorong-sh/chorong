# Changelog

## [0.4.0](https://github.com/chorong-sh/chorong/compare/v0.3.0...v0.4.0) (2026-12-29)


### Features

* add OpenCode support across toolcli, factory, and agentbus ([1a21c08](https://github.com/chorong-sh/chorong/commit/1a21c08cb78bcf7e3587ff72e317e2afe49a960c))
* **agentbus,factory:** add workspace in-use checks with exit codes ([f41b434](https://github.com/chorong-sh/chorong/commit/f41b434ec1e371a8197473c8fd13a70226d7644f))
* **agentbus:** add reload-config command and SIGHUP config reload ([afaa8bc](https://github.com/chorong-sh/chorong/commit/afaa8bc1fb6e9b5d74e577baf0d555dd1c220f7a))
* **agentbus:** explain unresolved cd targets in lease hook denials ([16652ce](https://github.com/chorong-sh/chorong/commit/16652ce977606aad0649b3b0adf5b83068d34b03))
* **agentbus:** log tunnel and outbox stderr with rotation ([248bac5](https://github.com/chorong-sh/chorong/commit/248bac5a4c2f5947fa654de4ef5d7788b7671d24))
* **decide:** copy only the quoted text from the TUI and web ([35a3394](https://github.com/chorong-sh/chorong/commit/35a3394625d6cd19eaef32d9b4522d123f8814f8))
* **decide:** verify raw notify pane owner before answer delivery ([2403593](https://github.com/chorong-sh/chorong/commit/24035932b519f93f16bb6d983c40c7fa6896aa50))
* **factory:** add caller_bus config and --caller-bus flag ([4cbf078](https://github.com/chorong-sh/chorong/commit/4cbf078d68bde102b5e666e7799909b9c7cf7063))
* **factory:** add cap_excludes_done_claims gate option ([db2cb47](https://github.com/chorong-sh/chorong/commit/db2cb470b48c5ef78103b0f6d24869569fb9243e))
* **factory:** add claimable check, project mappings, multi-step claims ([4cc782a](https://github.com/chorong-sh/chorong/commit/4cc782a31f19b1eb41c77ac1eecf8b6141e71071))
* **factory:** add next --include-blocked flag ([4d66fdb](https://github.com/chorong-sh/chorong/commit/4d66fdb67c36d19bbcd94e9e8e2799434d2213f3))
* **gh-merge:** read required checks from live branch rule in preflight ([8aabce2](https://github.com/chorong-sh/chorong/commit/8aabce279cba02387b55f5d33d4125cdfe72df56))
* migrate pkg/outbox, gh-outbox, slackwatch, and gh-pr-review ([646cfba](https://github.com/chorong-sh/chorong/commit/646cfba39a58fdd7929418a20ac7f4b4d22d677d))
* **prsync:** add team-request dispatch kind for reviewer teams ([3309abb](https://github.com/chorong-sh/chorong/commit/3309abb81b45026b30bcc4954a849052a92f35af))
* **prsync:** re-read review threads right before dispatch ([7005548](https://github.com/chorong-sh/chorong/commit/7005548c0bc684f69836ab096ab09efc4e2625a5))
* **prsync:** reload loop config each round and on SIGHUP ([a0a43cf](https://github.com/chorong-sh/chorong/commit/a0a43cf3a2acaea9a4939c2b0b90f0e00f09a61d))
* **quotapace:** add plan roll to restart plans after a window reset ([a854e0e](https://github.com/chorong-sh/chorong/commit/a854e0e7a0ca389c3c2b8b80a9e259d18ec44ac9))


### Bug Fixes

* **agentbus:** allow unguarded worktree remove and prune in lease hook ([f2713c8](https://github.com/chorong-sh/chorong/commit/f2713c8bd711ef58e6f52a7be31a998b0b31682e))
* **agentbus:** avoid subagent lease UUIDs and clear stuck needs-adopt ([1507121](https://github.com/chorong-sh/chorong/commit/1507121d643a8ae0100652dc911b3557f8a7d90c))
* **agentbus:** ignore agy Auto mode placeholder and muted-gray style ([2163247](https://github.com/chorong-sh/chorong/commit/216324789e4841cbc549fddc8c741e1688377ade))
* **agentbus:** improve stale-lease recovery and agent UX ([f6aad36](https://github.com/chorong-sh/chorong/commit/f6aad36fe4c71715230972fd512e812914b87b65))
* **agentbus:** keep needs-adopt on release against older daemons ([8ed7b56](https://github.com/chorong-sh/chorong/commit/8ed7b5620a9b0794463906adb01e12b7dc477134))
* **agentbus:** parse agy composer above background-task footer block ([57564ae](https://github.com/chorong-sh/chorong/commit/57564ae68ca8a2c0a835c6b919666b57deaef63a))
* **agentbus:** refuse sandboxed agentbusd and keep sockets on EPERM ([816b928](https://github.com/chorong-sh/chorong/commit/816b92828ce047fe8dc6d0937aadb3651f74a711))
* **agentbus:** unblock stuck needs-adopt lease holders ([d01f1a5](https://github.com/chorong-sh/chorong/commit/d01f1a5a90559dc16833008436cc76caf7139025))
* **decide:** focus local agentbus owners from the inbox ([#178](https://github.com/chorong-sh/chorong/issues/178)) ([911a218](https://github.com/chorong-sh/chorong/commit/911a2182ac456ff077bead38e5cd9e194df7bc9f))
* **factory:** add timeout, retry, and cache TTL for sync transitions ([a623fd1](https://github.com/chorong-sh/chorong/commit/a623fd1cfc5f55a5bc6a07ae58c657be98579ba7))
* **factory:** base worktrees on origin/&lt;base&gt; and fast-forward main ([1250abc](https://github.com/chorong-sh/chorong/commit/1250abc7cfaa7c27fcf26270c2cbd915a2051ff9))
* **factory:** clear claims of Done items without tracker writes ([cbbd4bd](https://github.com/chorong-sh/chorong/commit/cbbd4bd1ebef9c4070f20822c1b03c01982bc360))
* **factory:** delete orphaned factory/&lt;slug&gt; branch on worktree cleanup ([ceed7cf](https://github.com/chorong-sh/chorong/commit/ceed7cf1b3b934f2ea4caeca0f4114cb0e894710))
* **factory:** handle stale claims, timeouts, and timing in settle ([3a159dc](https://github.com/chorong-sh/chorong/commit/3a159dcdb8b0035e300699f06e6a0a2ca4299a76))
* **factory:** re-read live transitions per step and show mirror status ([9a33fc4](https://github.com/chorong-sh/chorong/commit/9a33fc4f705d18df156b1f3612e2f3b66906bb92))
* **factory:** refresh stale mirror items and open GitHub issues on sync ([a3fb431](https://github.com/chorong-sh/chorong/commit/a3fb431cbe7e0a88b4ca9c1a28420a667c9cfa03))
* **factory:** require closing keyword for GitHub merge-mode commits ([f2ab367](https://github.com/chorong-sh/chorong/commit/f2ab36782d891ff6e2fa50d09543f3c836a7f785))
* **factory:** resolve update versions from chorong ([70ba9e5](https://github.com/chorong-sh/chorong/commit/70ba9e54eada889afdb14a268e36444ef62a31d3)), closes [#219](https://github.com/chorong-sh/chorong/issues/219)
* **factory:** restrict multi-step claim paths to safe intermediates ([3c78fac](https://github.com/chorong-sh/chorong/commit/3c78facf591f94e9d1b85ff5c7cd799b8742d4fb))
* **factory:** retry deferred tab close and worktree cleanup on settle ([93f3bf3](https://github.com/chorong-sh/chorong/commit/93f3bf339db161c8780e992e2d62b8590fea0dd5))
* **factory:** scope max_workers per source and align gate --source ([b6bf741](https://github.com/chorong-sh/chorong/commit/b6bf7411720891b9868becdb605433905ca80162))
* **factory:** scope settleActive and settlePendingCleanups to --source ([ce008e6](https://github.com/chorong-sh/chorong/commit/ce008e6f5184e03bf8e14c4a8d6ff3ff17259978))
* **factory:** scope tick/run advisory locks per source ([1b6a19c](https://github.com/chorong-sh/chorong/commit/1b6a19c23ff1e77d4dafa2ee8882576379811a24))
* **factory:** skip and refuse parents whose children are all done ([162f216](https://github.com/chorong-sh/chorong/commit/162f2165cefe42a4b24dd8108ca573a9f272e1ab))
* **factory:** skip main checkout lease and git gates for worktrees ([98852c2](https://github.com/chorong-sh/chorong/commit/98852c2d185a5e3ed262a4afe611f99eb0930645))
* **factory:** treat unknown-beyond transitions as claimable ([0c30fc7](https://github.com/chorong-sh/chorong/commit/0c30fc792e45b0fa845266e2172d77b7d1b37db8))
* **factory:** wait on pane ID and close tab before worktree removal ([0b5351a](https://github.com/chorong-sh/chorong/commit/0b5351a490d223b51d93b6a173e671e1cebc5eb1))
* **prsync:** keep slash command first in team-request prompt ([94129e4](https://github.com/chorong-sh/chorong/commit/94129e4902876bafc10ebfee07f9b66c242354c5))
* **prsync:** resolve repo checkout in dry-run gate check ([6d5c9b0](https://github.com/chorong-sh/chorong/commit/6d5c9b088d08bcdd01ed14c7de945ca40bc130b3))
* **prsync:** scope workdir lease gating to the PR repository ([b3f9e3c](https://github.com/chorong-sh/chorong/commit/b3f9e3c2f510aeb16ec19c75c1a2c9a59923d67d))
* **prsync:** type leading slash team-requests and detect refusals ([6696190](https://github.com/chorong-sh/chorong/commit/6696190c7a37d6a3c99e215a3f1d454dbb6cf71b))


### Documentation

* **agents:** instruct agents to use Bazel instead of go test ([1900dc3](https://github.com/chorong-sh/chorong/commit/1900dc3de47ced62d28547c0fe454322b9b4d05b))

## [0.3.0](https://github.com/chorong-sh/chorong/compare/v0.2.0...v0.3.0) (2026-12-16)


### Features

* **agentbus:** add daemon/service subcommands and singleton check ([696029f](https://github.com/chorong-sh/chorong/commit/696029f9cd866a49c311fa68c8c2eee234b5635f))
* **agentbus:** add Paseo transport plugin (agentbus-paseo-plugin) ([c843a76](https://github.com/chorong-sh/chorong/commit/c843a7600fcf313ea5de8095d48695c50a38ac5f))
* **agentbus:** add v1 stdio transport plugin adapter and [transports] ([0552749](https://github.com/chorong-sh/chorong/commit/055274914176c956d3aa2056e07371746f805883))
* **agentbus:** decouple handle routing and identification from herdr ([41f704a](https://github.com/chorong-sh/chorong/commit/41f704a2697c860dacecc186dbee7411d2d00a04))
* **agentbus:** include agy in default lease_ignore_procs ([ad6d0bc](https://github.com/chorong-sh/chorong/commit/ad6d0bc53427c4605d3fa493f6978b581c3dff5c))
* **agentbus:** release agentbus-paseo-plugin and update READMEs ([dfdfcc5](https://github.com/chorong-sh/chorong/commit/dfdfcc5b866abd47d9d9e8ac1feabde68513c776))
* **agentbus:** scan dialogs concurrently with read and scan timeouts ([9c2a79f](https://github.com/chorong-sh/chorong/commit/9c2a79f2c9b405ca525881a5327b92dc66e32100))
* **agentbus:** support agy composer parsing and dialog detection ([151a24e](https://github.com/chorong-sh/chorong/commit/151a24e5d1b346aa618baecdd855c79ad7194342))
* **agentbus:** support agy hooks (install-hooks, prompt-hook, lease) ([94d2114](https://github.com/chorong-sh/chorong/commit/94d21147806dfc44cb8a7a34a86c0f6895c0ba04))
* **agentbus:** support agy in hibernate, wake, and restart ([1f1ac86](https://github.com/chorong-sh/chorong/commit/1f1ac861841a7394da79a9c56606ff375738b33c))
* **agentbus:** support agy transcripts for last-turn & verification ([1786462](https://github.com/chorong-sh/chorong/commit/17864628f4a71a43b353b6159e955f844a90b4ae))
* **agentbus:** support send-only systemd service callers ([58f23f3](https://github.com/chorong-sh/chorong/commit/58f23f396f22c80d30ac8a0933b21bb402cc10e9))
* **decide:** A2UI Badge and state-colored Table cells ([#149](https://github.com/chorong-sh/chorong/issues/149)) ([eb1c6b2](https://github.com/chorong-sh/chorong/commit/eb1c6b260db2440ae3f35f7d6117951327d9e58e))
* **decide:** A2UI BarChart in rich bodies ([#146](https://github.com/chorong-sh/chorong/issues/146)) ([439bc2a](https://github.com/chorong-sh/chorong/commit/439bc2af4a807ac4b002f1278a81b75d7637b86b))
* **decide:** A2UI Code block with a diff variant ([#151](https://github.com/chorong-sh/chorong/issues/151)) ([cdca5d1](https://github.com/chorong-sh/chorong/commit/cdca5d11e794efd3fee08cd60f97d0f4a4613b68))
* **decide:** A2UI Details to fold long evidence ([#152](https://github.com/chorong-sh/chorong/issues/152)) ([cc9a335](https://github.com/chorong-sh/chorong/commit/cc9a3355aed1b4850036d042e8ff6938f7fc7ee5))
* **decide:** A2UI PullRequest chip in rich bodies ([#150](https://github.com/chorong-sh/chorong/issues/150)) ([8269142](https://github.com/chorong-sh/chorong/commit/8269142ca7f2184803069ecab25b45e973e8a872))
* **decide:** accept A2UI bodies written as a tree ([#153](https://github.com/chorong-sh/chorong/issues/153)) ([264c918](https://github.com/chorong-sh/chorong/commit/264c9183de947412f500fc326934297310de9434))
* **decide:** place Chart points by time and draw a plan line ([#154](https://github.com/chorong-sh/chorong/issues/154)) ([652e2e8](https://github.com/chorong-sh/chorong/commit/652e2e8145b2abe293ac237768299a8cffab43fd))
* **decide:** verify closed answers and human messages by cite ([9cb986f](https://github.com/chorong-sh/chorong/commit/9cb986fe046aaf00ad9b72ac6ce4cfc2a392ef14))
* **factory:** add --fix-pass and cap PR exclusion for max_in_flight ([be98030](https://github.com/chorong-sh/chorong/commit/be98030e981b60ff715ce57459fdc53b7d6a1bf2))
* **factory:** skip open-children check on start --fix-pass ([41b1ad6](https://github.com/chorong-sh/chorong/commit/41b1ad6820a3614eed194eda50886dc79f9b0c6c))
* **gh-nudge:** only remind PRs created before a configured time ([86dc1d8](https://github.com/chorong-sh/chorong/commit/86dc1d8787d5f416039b416882e97f18c38a9065))
* **gh-throttle:** smooth search-kind bursts within per-minute budget ([a151a44](https://github.com/chorong-sh/chorong/commit/a151a443a795a6c0e4f30781ad6a60edd3135ba5))
* **lint:** add nogo analyzers for time.Sleep and time.Now in tests ([7f91942](https://github.com/chorong-sh/chorong/commit/7f91942cb576e292c4f96f271447d6a307369f56))
* **prsync:** add dispatch_catchup_retry for conflicting catch-ups ([b5911e8](https://github.com/chorong-sh/chorong/commit/b5911e85586829167faf915ef93b97a485faf614))
* **prsync:** add dispatch_catchup_when = "conflicts" ([fbb815a](https://github.com/chorong-sh/chorong/commit/fbb815a13c55848b9315f206496f9daafc731e0e))
* **prsync:** add per-PR hold file and hold labels for loop dispatch ([b20e008](https://github.com/chorong-sh/chorong/commit/b20e00804a2e990a6403e19c4a7dfb6f0b87cb89))
* **prsync:** dispatch PR-level review bodies and top-level comments ([63301cd](https://github.com/chorong-sh/chorong/commit/63301cd43131bf80521c49ef79ccc0752c5e2f69))
* **prsync:** re-fetch PRs with UNKNOWN merge state ([931bfce](https://github.com/chorong-sh/chorong/commit/931bfce9ef5654185e8e5637f36680cae6724fde))
* **quotapace:** add Braille sub-pixel dashboard chart with colors ([b89b01a](https://github.com/chorong-sh/chorong/commit/b89b01ae71c756420421fa3fd4a0c7578b1c7726))
* **quotapace:** bend plan set lines with --split day/night/weekend shares ([#143](https://github.com/chorong-sh/chorong/issues/143)) ([8e05a7d](https://github.com/chorong-sh/chorong/commit/8e05a7d25b2be4ba496bf90c9822ceaf63b4900d))
* **quotapace:** migrate quotapace from jaeyeom/experimental ([#128](https://github.com/chorong-sh/chorong/issues/128)) ([f815799](https://github.com/chorong-sh/chorong/commit/f81579976d8daea4d7448fa4ec6da024657857cc))
* **service:** standardize service subcommands and singleton locking ([2498d44](https://github.com/chorong-sh/chorong/commit/2498d441da42c98b09b703dbff67bcfb8f8c19a2))
* **test:** forbid live host supervisors and daemons in tests ([1fb017d](https://github.com/chorong-sh/chorong/commit/1fb017d4b4b79b582e95f9d97cb484f9e550991d)), closes [#169](https://github.com/chorong-sh/chorong/issues/169)


### Bug Fixes

* **agentbus:** resolve configured service callers in whoami ([9bff9d2](https://github.com/chorong-sh/chorong/commit/9bff9d2c659f7b2bcc36f2ac2593c76f5180ebb2))
* **agentbus:** treat Claude's queued-message hint as an empty composer ([#137](https://github.com/chorong-sh/chorong/issues/137)) ([e449349](https://github.com/chorong-sh/chorong/commit/e4493493726a3d2613fa73a1ca21ab6e91a01fad))
* **agentbus:** treat post-error resend placeholder as empty and resend ([9ed947d](https://github.com/chorong-sh/chorong/commit/9ed947deb281aff436a258248282156ce9321602))
* **agentbus:** validate lease --path and print checkout key ([a755735](https://github.com/chorong-sh/chorong/commit/a7557359200a2dfb4f1a65a23551fe2c657bd6be))
* **decide:** draw the caret on the cursor rune over wide characters ([#127](https://github.com/chorong-sh/chorong/issues/127)) ([fe4f8e6](https://github.com/chorong-sh/chorong/commit/fe4f8e6c2e9339d75de8944f3475653db48f0ffd))
* **decide:** parse legacy record fields and skip superseded in digest ([1e81394](https://github.com/chorong-sh/chorong/commit/1e81394202830bb0ba2b29af83d8012bfd9776bc))
* **decide:** select an adjacent row when an inbox item disappears ([#157](https://github.com/chorong-sh/chorong/issues/157)) ([7960b30](https://github.com/chorong-sh/chorong/commit/7960b3098b39aca948eeb8250bea820be7b9ce52))
* **factory:** rank GitHub native Priority=Low after unset priority ([656f072](https://github.com/chorong-sh/chorong/commit/656f072e6acd02acff02409f4bbbe8f2a494d441))
* **factory:** retry Jira 429/503 with default backoff ([dbfd524](https://github.com/chorong-sh/chorong/commit/dbfd52483c41e2db433f4d3a2f5910a54e31834b))
* **factory:** scope min_start_interval per source ([07325e1](https://github.com/chorong-sh/chorong/commit/07325e198deec659abd8a9d2de11448c7cd40ab8))
* **gh-ask:** handle /changes split view left-side ask ([aa3bc55](https://github.com/chorong-sh/chorong/commit/aa3bc55f921bee65415eafe2f835bf875536e8a0))
* **prsync:** populate and cache PR.DefaultBranch during scan ([02b7f1e](https://github.com/chorong-sh/chorong/commit/02b7f1e4db3e56c42177eee50803abe566fbd430))
* **prsync:** rank team-cover without load on rate limit or call cap ([b84c34e](https://github.com/chorong-sh/chorong/commit/b84c34e59aebbf0adcdf7c24f6f255fb8642a66a))


### Documentation

* **factory:** document blocking links and priority management in skill ([5fcdaa0](https://github.com/chorong-sh/chorong/commit/5fcdaa035c4e55656f7cba088eeafb1da3ef1e1f))

## [0.2.0](https://github.com/chorong-sh/chorong/compare/v0.1.1...v0.2.0) (2026-12-05)


### Features

* **agentbus:** add report-failure subcommand ([69f6c38](https://github.com/chorong-sh/chorong/commit/69f6c38b6c289591f6205cbcd20e892ee2eb75fb))
* **agentbus:** add restart command to hand off, park, and relaunch ([279901a](https://github.com/chorong-sh/chorong/commit/279901af895580a067daff19c267a6764ca27629))
* **agentbus:** migrate install and notify to pkg/service and pkg/notify ([567db38](https://github.com/chorong-sh/chorong/commit/567db3896becec4cc44ffc16ea98d585ecaec9e2))
* **agentbus:** notify on dead or overdue lease holders ([a148430](https://github.com/chorong-sh/chorong/commit/a148430327d8346200d4ab704e43fccfdc24bf2a))
* **decide:** a ⋮ menu in each channel feed post's bubble corner ([#102](https://github.com/chorong-sh/chorong/issues/102)) ([4cbdecb](https://github.com/chorong-sh/chorong/commit/4cbdecb6ab3efe8324433acdc892eb20f45f55c3))
* **decide:** a hidden sidebar on a wide screen leaves the slim rail ([#105](https://github.com/chorong-sh/chorong/issues/105)) ([3a3cb9a](https://github.com/chorong-sh/chorong/commit/3a3cb9a6784de7889f7865849776f0a7a3076d26))
* **decide:** A2UI input components as answer values ([#62](https://github.com/chorong-sh/chorong/issues/62)) ([06788bf](https://github.com/chorong-sh/chorong/commit/06788bfd62d2d36bbfe16caae1a866e3dc162a03))
* **decide:** A2UI Tabs in rich bodies ([#67](https://github.com/chorong-sh/chorong/issues/67)) ([3036345](https://github.com/chorong-sh/chorong/commit/303634544424376025e7cb002fb36ecc219fecd7))
* **decide:** add an opt-in Air style to decide web ([#43](https://github.com/chorong-sh/chorong/issues/43)) ([0c1cb66](https://github.com/chorong-sh/chorong/commit/0c1cb6626ef630501a8bfbd6225db7a6bf20da0d))
* **decide:** answer options and approvals from my pending reply in decide web ([#49](https://github.com/chorong-sh/chorong/issues/49)) ([3585451](https://github.com/chorong-sh/chorong/commit/358545109fc64760d2c97522905c49d8facd143e))
* **decide:** archive quiet threads that do not need me ([#76](https://github.com/chorong-sh/chorong/issues/76)) ([cc7d3f3](https://github.com/chorong-sh/chorong/commit/cc7d3f3ba4a0fe00b3828915d75bcac13c704311))
* **decide:** ask twice before replying where no agent may read it ([#90](https://github.com/chorong-sh/chorong/issues/90)) ([c736293](https://github.com/chorong-sh/chorong/commit/c736293a9af31f35ebf39d31bea4bf505d6021b8))
* **decide:** attach screenshots to asks and replies ([#64](https://github.com/chorong-sh/chorong/issues/64)) ([035bad9](https://github.com/chorong-sh/chorong/commit/035bad97ad3eb0cd51111351772331fe566cfc4d))
* **decide:** badge the Inbox with the threads waiting on me, not the unread ones ([#95](https://github.com/chorong-sh/chorong/issues/95)) ([c325ed2](https://github.com/chorong-sh/chorong/commit/c325ed2cc683d0097ef8946ac6247eac6dfa1fe8))
* **decide:** bottom-left toast with a time-left bar ([#68](https://github.com/chorong-sh/chorong/issues/68)) ([863177f](https://github.com/chorong-sh/chorong/commit/863177fd9bc456232becb2de21191c0dac9958d3))
* **decide:** centered confirmation dialogs on desktop ([#70](https://github.com/chorong-sh/chorong/issues/70)) ([b5fa52e](https://github.com/chorong-sh/chorong/commit/b5fa52e3c23c06209815c5b51be372341ff00201))
* **decide:** derive per-agent status from bus and open items ([161f551](https://github.com/chorong-sh/chorong/commit/161f55170e8b32d05e4d3b6941623be041281c9c))
* **decide:** drag sections and channels to reorder the sidebar ([#71](https://github.com/chorong-sh/chorong/issues/71)) ([59838f7](https://github.com/chorong-sh/chorong/commit/59838f7873fcadb2d7364e8f786a314100e24b2e))
* **decide:** edit a message in place for live progress cards ([#66](https://github.com/chorong-sh/chorong/issues/66)) ([df17482](https://github.com/chorong-sh/chorong/commit/df17482bb2c419d1eaf5aaccacfb8193f5ac5ccc))
* **decide:** fade the chip and folder rows' edge where more scroll ([#94](https://github.com/chorong-sh/chorong/issues/94)) ([c573e4a](https://github.com/chorong-sh/chorong/commit/c573e4a84fef3334a47409a491dcf364c2e10b2c))
* **decide:** group the decide web sidebar into channels and sections ([#45](https://github.com/chorong-sh/chorong/issues/45)) ([f4a0506](https://github.com/chorong-sh/chorong/commit/f4a05061a63705ddb86f552719b0510b410eff8b))
* **decide:** hand a thread to a working agent and back ([d37e07c](https://github.com/chorong-sh/chorong/commit/d37e07c235b7c4422c89f4d6afa9200ca716697e))
* **decide:** iOS home screen status bar and monochrome chrome icons ([#73](https://github.com/chorong-sh/chorong/issues/73)) ([11151da](https://github.com/chorong-sh/chorong/commit/11151da2a26c5b7fb1adedc62e88bf32122a2f7d))
* **decide:** keep phone Settings choices on one row and drop key hints on touch ([#97](https://github.com/chorong-sh/chorong/issues/97)) ([89bfd1c](https://github.com/chorong-sh/chorong/commit/89bfd1c42a2819c71b4e3de60e97df87e7c96b65))
* **decide:** let decide web hide shortcut hints, and keep Shift+Enter and IME Enter typing ([#54](https://github.com/chorong-sh/chorong/issues/54)) ([180a7e5](https://github.com/chorong-sh/chorong/commit/180a7e5488648fdf7c89d6889a76764ce7b784c6))
* **decide:** make decide.el an Emacs package and fix stale paths ([db38528](https://github.com/chorong-sh/chorong/commit/db385282331c1be8ef70c2da862c345ab8a8342c))
* **decide:** manager decision records and daily digest ([1241311](https://github.com/chorong-sh/chorong/commit/1241311fe29b6fb409071891e5c730292bdbda8c))
* **decide:** mark threads whose agent never picked up my answer ([#89](https://github.com/chorong-sh/chorong/issues/89)) ([afea506](https://github.com/chorong-sh/chorong/commit/afea5064f44e4982e2a08a679db79b1ef715926b))
* **decide:** message a channel's session from a box under its feed ([#99](https://github.com/chorong-sh/chorong/issues/99)) ([eda41c3](https://github.com/chorong-sh/chorong/commit/eda41c3d5b6cb4d4e919c9b895d89233cafd5dbb))
* **decide:** name and rename sidebar sections in place ([#69](https://github.com/chorong-sh/chorong/issues/69)) ([9428e4e](https://github.com/chorong-sh/chorong/commit/9428e4eeb2e1e0f9170c6642d4f8bfa96fe581c0))
* **decide:** name the open thread in the top bar and keep back in reach on a phone ([#93](https://github.com/chorong-sh/chorong/issues/93)) ([321c8c0](https://github.com/chorong-sh/chorong/commit/321c8c014e35cbdc312757df546361e89d9a3412))
* **decide:** one corner radius for every Air bubble ([#107](https://github.com/chorong-sh/chorong/issues/107)) ([f79d58d](https://github.com/chorong-sh/chorong/commit/f79d58d56ddcca060291edb14575f3b2d75c8128))
* **decide:** open the next row after answering, archiving or snoozing ([#56](https://github.com/chorong-sh/chorong/issues/56)) ([a215528](https://github.com/chorong-sh/chorong/commit/a215528da8904cb05751712f8a5e26f50952c009))
* **decide:** optional A2UI rich bodies on asks and replies ([#52](https://github.com/chorong-sh/chorong/issues/52)) ([fc12d43](https://github.com/chorong-sh/chorong/commit/fc12d43c7a50ca2f098f728012a085679878da5f))
* **decide:** paste, drop or pick images into a decide web reply ([#109](https://github.com/chorong-sh/chorong/issues/109)) ([c569009](https://github.com/chorong-sh/chorong/commit/c56900933c9967e9fc5f7f1603b048ce7e7140a0))
* **decide:** phone drawer, keyboard-aware reply and touch sizing in decide web ([#79](https://github.com/chorong-sh/chorong/issues/79)) ([adc9ef6](https://github.com/chorong-sh/chorong/commit/adc9ef65970611d714a9e1fa8aa063c8ffd10299))
* **decide:** quiet archive moves read threads out of the inbox without closing them ([#77](https://github.com/chorong-sh/chorong/issues/77)) ([49f20e8](https://github.com/chorong-sh/chorong/commit/49f20e856e6f6e961d0e76a0a301f7b777e3be49))
* **decide:** render bullet lines as lists in decide web ([#44](https://github.com/chorong-sh/chorong/issues/44)) ([145947f](https://github.com/chorong-sh/chorong/commit/145947f8e3d41cabc14680995d22f4eb0773e4e7))
* **decide:** resize the list against the thread on the split tier ([#84](https://github.com/chorong-sh/chorong/issues/84)) ([903d1bd](https://github.com/chorong-sh/chorong/commit/903d1bddee3cc829c080f0f79756463151042b88))
* **decide:** say Archived · in Done on a thread the inbox no longer shows ([#100](https://github.com/chorong-sh/chorong/issues/100)) ([65c334a](https://github.com/chorong-sh/chorong/commit/65c334ab7a123c6dcc1fbb84a91b8ea490fe6d94))
* **decide:** search past human answers with stable cites and topic tags ([1c0aff4](https://github.com/chorong-sh/chorong/commit/1c0aff4425eca43fa89c3acc5e1771628a99d793))
* **decide:** send a reply from a button inside a one-line reply box ([#104](https://github.com/chorong-sh/chorong/issues/104)) ([7a03de6](https://github.com/chorong-sh/chorong/commit/7a03de6e4ec11b99ce0b0c0191fd9d99ca5690cb))
* **decide:** show class names on decide web chips and badges ([#60](https://github.com/chorong-sh/chorong/issues/60)) ([bfaa33d](https://github.com/chorong-sh/chorong/commit/bfaa33d1aaf16ba44953bab968b970b3e680db8a))
* **decide:** show my option choice at once while the answer saves ([#122](https://github.com/chorong-sh/chorong/issues/122)) ([d8a3130](https://github.com/chorong-sh/chorong/commit/d8a31305a6bea12b1b9a2bd3fa25ef82eb4b6e0d))
* **decide:** show only threads waiting on me in decide web ([#50](https://github.com/chorong-sh/chorong/issues/50)) ([92014bf](https://github.com/chorong-sh/chorong/commit/92014bf82a3e6999013e9f9a84a32605b403545e))
* **decide:** show the connection state as a colored dot ([#101](https://github.com/chorong-sh/chorong/issues/101)) ([92d0199](https://github.com/chorong-sh/chorong/commit/92d0199e7fa1fc4d52940d4f919ba9f7ac62c8f0))
* **decide:** show the Decision badge on Air rows like every other class ([#92](https://github.com/chorong-sh/chorong/issues/92)) ([4a08d2b](https://github.com/chorong-sh/chorong/commit/4a08d2b53cad8756f4b57eb13b1e95a7365658ac))
* **decide:** show which threads I flagged or thumbs-upped ([#83](https://github.com/chorong-sh/chorong/issues/83)) ([6c9f256](https://github.com/chorong-sh/chorong/commit/6c9f256d77f3cf6f7d910fa733779703e218f1e4))
* **decide:** slim rail and one-pane layouts for tablet widths in decide web ([#78](https://github.com/chorong-sh/chorong/issues/78)) ([d44347b](https://github.com/chorong-sh/chorong/commit/d44347b65615f572e51cd78dcb07cfd1fa53db3b))
* **decide:** stack Air rows in a narrow list so the subject keeps its width ([#91](https://github.com/chorong-sh/chorong/issues/91)) ([b35e7ec](https://github.com/chorong-sh/chorong/commit/b35e7ec39543ae58e1081c4eefa64f8b6a1fecfe))
* **decide:** thread actions in one ⋮ dropdown ([#74](https://github.com/chorong-sh/chorong/issues/74)) ([2542ca0](https://github.com/chorong-sh/chorong/commit/2542ca03e91392506e375184b1a742b6dcf418ae))
* **decide:** verify answers and forward only verified ones ([66a2507](https://github.com/chorong-sh/chorong/commit/66a25071f1a1c0084bc8681b6a4eaf15bedf052c))
* **factory:** add factory service and configurable [[notify]] alerts ([7d8c0d4](https://github.com/chorong-sh/chorong/commit/7d8c0d4c7704c5fbbb3c0ed5cdd9f7b0721da0eb))
* **factory:** match native GitHub Effort field in agent_rule ([b8982f1](https://github.com/chorong-sh/chorong/commit/b8982f12024d3fc9b3612097fd09a1c701fc4fbb))
* **gh-approve:** apply viewed marks with --apply-viewed-only ([df06462](https://github.com/chorong-sh/chorong/commit/df064629ffcdc1f6ed1e7f684cc7e2778e38c23e))
* **gh-merge:** support merge_scope approved-by-me and merge_method ([6de0d3f](https://github.com/chorong-sh/chorong/commit/6de0d3f6d30e4599e66b0fd1b24c663d7378a6a4))
* **notify:** add configurable event notification library ([2580903](https://github.com/chorong-sh/chorong/commit/2580903685f05700d6f68476473d50840c7947ab))
* **prsync:** add cross-process in-flight registry and ambiguous tab skip ([82a456b](https://github.com/chorong-sh/chorong/commit/82a456ba77ab2a0923cfba22d4482334d3c6d92e))
* **prsync:** add dispatch_threads=unresolved for author-last threads ([b9cbbfd](https://github.com/chorong-sh/chorong/commit/b9cbbfda9645b6dd3757dfe2b502913e0a4f4c03))
* **prsync:** add loop round dedupe, quiet pause, and rate-limit pause ([75511dc](https://github.com/chorong-sh/chorong/commit/75511dc777de79d09c199a196f21db2abb408783))
* **prsync:** add loop_round_hook and loop_round_log ([8dda784](https://github.com/chorong-sh/chorong/commit/8dda784d7eeb2a4a6f7dbf1a7396fcf6bc7d9439))
* **prsync:** auto catch-up for BEHIND/DIRTY PRs (dispatch_catchup_when) ([40b8ca2](https://github.com/chorong-sh/chorong/commit/40b8ca2e5c45f0e3d6d0f002dd19b5af6e9826b2))
* **prsync:** harden parallel lease instructions and report blocked holders ([76e2893](https://github.com/chorong-sh/chorong/commit/76e289336355d29ac888c0c18d3ba17d9ff47651))
* **release:** add POSIX install.sh script for prebuilt binaries ([c5153a3](https://github.com/chorong-sh/chorong/commit/c5153a37534f220e6eb84e32cffb6d57f5acae92)), closes [#15](https://github.com/chorong-sh/chorong/issues/15)
* **service:** add cross-platform user service and scheduler manager ([eb68fca](https://github.com/chorong-sh/chorong/commit/eb68fca5b073981bced14385c47e1502cc7e750d))


### Bug Fixes

* **agentbus,remotecall:** eliminate parallel ETXTBSY flake and add macOS lsof fallback ([fc46ff6](https://github.com/chorong-sh/chorong/commit/fc46ff646eeb0368a0cf2441b9c2bc581ee2e877))
* **agentbus:** deliver to an unfocused pane that is scrolled up ([#119](https://github.com/chorong-sh/chorong/issues/119)) ([d676e31](https://github.com/chorong-sh/chorong/commit/d676e315a301bf97c736f19c48c56538013db5f4))
* **agentbus:** release a linked worktree by detaching at origin ([#120](https://github.com/chorong-sh/chorong/issues/120)) ([61fcd49](https://github.com/chorong-sh/chorong/commit/61fcd494dcc66279cb90902cb9dbe5822ee58272))
* **agentbus:** resume in place and keep record on in-pane wake ([6fe7c9a](https://github.com/chorong-sh/chorong/commit/6fe7c9a291ec7dd65ee9212746e6ac099c29b186))
* **decide/inboxrpc:** wait for Watcher.Run exit before TempDir cleanup ([bda27df](https://github.com/chorong-sh/chorong/commit/bda27df81055708c23854fe7a17fdc5763405008))
* **decide:** ⋮ buttons as small fixed circles ([#72](https://github.com/chorong-sh/chorong/issues/72)) ([b04911f](https://github.com/chorong-sh/chorong/commit/b04911f1087f97f0bf613a32f8b0e619de8ec23a))
* **decide:** a bare ⋮ on touch, with no circle, on thread messages ([#108](https://github.com/chorong-sh/chorong/issues/108)) ([0b6742d](https://github.com/chorong-sh/chorong/commit/0b6742dfc511371f3ee4a3c365de68f8c7e1cc4a))
* **decide:** a calmer, readable Flag dialog ([#88](https://github.com/chorong-sh/chorong/issues/88)) ([d5c3e55](https://github.com/chorong-sh/chorong/commit/d5c3e55d44ff2dcb9bec942f8f7822d06bee69d7))
* **decide:** add createElementNS to fake document in web tests ([7caac63](https://github.com/chorong-sh/chorong/commit/7caac6339b242f7f8021c05448b41d2d0ff6533c))
* **decide:** clarify owner tab label and hide hint when owner has no tab ([93000fe](https://github.com/chorong-sh/chorong/commit/93000fe245bde3211a28718460faf336fcedf1ba))
* **decide:** color the installed app's title bar like the page ([#61](https://github.com/chorong-sh/chorong/issues/61)) ([9421ce4](https://github.com/chorong-sh/chorong/commit/9421ce4c07022812029c2a2ea1d2332ca549d1aa))
* **decide:** count read notes as the quiet number, not the badge ([#86](https://github.com/chorong-sh/chorong/issues/86)) ([1725c72](https://github.com/chorong-sh/chorong/commit/1725c723a08494ceff834581f03435542c02c6d2))
* **decide:** cut inbox titles by cell width, not rune count ([#115](https://github.com/chorong-sh/chorong/issues/115)) ([aa12f39](https://github.com/chorong-sh/chorong/commit/aa12f39966bf25d0961f9d251ade6cbcf2dab975))
* **decide:** end event streams at shutdown so decide web exits cleanly ([#98](https://github.com/chorong-sh/chorong/issues/98)) ([9ab8a0a](https://github.com/chorong-sh/chorong/commit/9ab8a0ac73f95525fe6b8c15c9593c2a6110b326))
* **decide:** grow the Air frame inset to the iPad safe areas ([#81](https://github.com/chorong-sh/chorong/issues/81)) ([1a6b539](https://github.com/chorong-sh/chorong/commit/1a6b539482c77bef077e4ea589aabbffe97b262a))
* **decide:** keep only each item's newest change in changes.json ([#121](https://github.com/chorong-sh/chorong/issues/121)) ([e66d842](https://github.com/chorong-sh/chorong/commit/e66d8425325841b88457ba31e3021e4834ecbc7f))
* **decide:** keep the open thread after answering, archiving or snoozing ([#112](https://github.com/chorong-sh/chorong/issues/112)) ([2a7423e](https://github.com/chorong-sh/chorong/commit/2a7423ec52a9c48f07cbb63d0492380724db3077))
* **decide:** keep wide decide web layouts out of the safe areas ([#80](https://github.com/chorong-sh/chorong/issues/80)) ([5e13194](https://github.com/chorong-sh/chorong/commit/5e13194c053689ae215fc0319e0fe08624a44c73))
* **decide:** move thread selection on detail.bottom and detail.top ([4b5eecc](https://github.com/chorong-sh/chorong/commit/4b5eecc397007365cc0753ea650e39159bc9cdfa))
* **decide:** no approval card on an approval already answered ([#113](https://github.com/chorong-sh/chorong/issues/113)) ([a7210a9](https://github.com/chorong-sh/chorong/commit/a7210a9ae5e39c4edf485efc6cc3d3da540fa7a0))
* **decide:** reopen a silent event stream so the inbox stays current ([#82](https://github.com/chorong-sh/chorong/issues/82)) ([2f43ebf](https://github.com/chorong-sh/chorong/commit/2f43ebfef5f14a2c8abcdd7b04b8bcc43c86ed46))
* **decide:** resync in full on page load instead of resuming the cache ([#106](https://github.com/chorong-sh/chorong/issues/106)) ([cf74b4b](https://github.com/chorong-sh/chorong/commit/cf74b4bd7cc435e67e803733db8af4cbc9b681d6))
* **decide:** show a chart's projected time in local time, short ([#96](https://github.com/chorong-sh/chorong/issues/96)) ([8cfc4e6](https://github.com/chorong-sh/chorong/commit/8cfc4e60e6d17d4791cbe309695802d34f7624be))
* **decide:** show an option answer once ([#75](https://github.com/chorong-sh/chorong/issues/75)) ([ad62946](https://github.com/chorong-sh/chorong/commit/ad629462aefc05d2a1ae2372fc6c6dcfd9037f44))
* **decide:** show textarea text under a forced light theme ([#39](https://github.com/chorong-sh/chorong/issues/39)) ([1fef249](https://github.com/chorong-sh/chorong/commit/1fef249d01ac0baa0b7c12dc42a76ed61f7663b5))
* **decide:** stop row actions from squeezing inbox rows ([#42](https://github.com/chorong-sh/chorong/issues/42)) ([048c1f0](https://github.com/chorong-sh/chorong/commit/048c1f0dc066ecb8a4069b03bf1e9d7dfda78098))
* **decide:** top-bar compose, a seated reply box and chat-style scrolling in decide web ([#53](https://github.com/chorong-sh/chorong/issues/53)) ([ed53024](https://github.com/chorong-sh/chorong/commit/ed53024675997d12bd8d6419c682604626e72fba))
* **decide:** wrap A2UI table cells on a phone ([#85](https://github.com/chorong-sh/chorong/issues/85)) ([ab3e359](https://github.com/chorong-sh/chorong/commit/ab3e359f25af809dd0aa41253a9891b44f01f7a4))
* **factory:** scope working-agent gate to cwd and respect lease ([195d614](https://github.com/chorong-sh/chorong/commit/195d614e21d57544f404d76ebf750eb88cb6d3e7))
* **release:** flatten single-tool archive README paths ([3fa65d6](https://github.com/chorong-sh/chorong/commit/3fa65d637eaea96567f30e397fd642aae9e16a67))

## [0.1.1](https://github.com/chorong-sh/chorong/compare/v0.1.0...v0.1.1) (2026-11-28)


### Bug Fixes

* **release:** quote GoReleaser ldflags and migrate repo guardrails ([534a73b](https://github.com/chorong-sh/chorong/commit/534a73b3b7c3d2a7431c56b19f62b65c71816344))

## 0.1.0 (2026-11-28)


### Features

* initial Wave 1 migration of chorong CLI tools ([867df71](https://github.com/chorong-sh/chorong/commit/867df71263cf0a873df21faf80bf3372459c01ff))


### Miscellaneous Chores

* release 0.1.0 ([eba7d24](https://github.com/chorong-sh/chorong/commit/eba7d240aad0798290bc96d615ca87ba72c73f99))

## Changelog

All notable changes to Chorong will be documented in this file.
