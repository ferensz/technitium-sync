# Changelog
All notable changes to this project will be documented in this file. See [conventional commits](https://www.conventionalcommits.org/) for commit guidelines.

- - -
## [v0.4.1](https://github.com/ferensz/technitium-sync/compare/0cff050618581efd123e1f3367e8eb9b46c8699b..v0.4.1) - 2026-12-05
#### Bug Fixes
- secure connection checks and isolate DNS ownership - ([0cff050](https://github.com/ferensz/technitium-sync/commit/0cff050618581efd123e1f3367e8eb9b46c8699b)) - [@ferensz](https://github.com/ferensz)

- - -

## [v0.4.0](https://github.com/ferensz/technitium-sync/compare/17ae073ecd666c635a1a367438d9883205798411..v0.4.0) - 2026-12-04
#### Bug Fixes
- (**auth**) bind saved tokens to the Technitium endpoint and TLS policy - ([fc9b136](https://github.com/ferensz/technitium-sync/commit/fc9b136a7683b0162e0c069ce7f4151454f9bfe1)) - [@ferensz](https://github.com/ferensz)
- (**compatibility**) require an nginx-ui version that can load the webapp - ([6883cae](https://github.com/ferensz/technitium-sync/commit/6883cae99fb623af8554c87af1e77445cfb046dc)) - [@ferensz](https://github.com/ferensz)
- (**integration**) verify and document scoped Technitium permissions - ([fb82c50](https://github.com/ferensz/technitium-sync/commit/fb82c5016aa30424e3aadd55ba9c8abd1b2e48f2)) - [@ferensz](https://github.com/ferensz)
- (**reconcile**) protect mixed record sets under the leave-alone policy - ([dea36c6](https://github.com/ferensz/technitium-sync/commit/dea36c63e769a5230fa9964460e25cbc30b2c09e)) - [@ferensz](https://github.com/ferensz)
- (**reconcile**) retain removed zones until DNS cleanup completes - ([6bad963](https://github.com/ferensz/technitium-sync/commit/6bad963c2ada0260dc314c158371cd7fb19ea400)) - [@ferensz](https://github.com/ferensz)
- (**reconcile**) serialize record overrides with active syncs - ([c3dcfb4](https://github.com/ferensz/technitium-sync/commit/c3dcfb44895c91d5453670fc635f099a3b90f78c)) - [@ferensz](https://github.com/ferensz)
- (**reconcile**) stop syncing when record overrides cannot be read - ([932723e](https://github.com/ferensz/technitium-sync/commit/932723eb7d1da951ca141a323ba14f8b8816bbbc)) - [@ferensz](https://github.com/ferensz)
- (**takeover**) recover interrupted dual-stack CNAME takeovers - ([99686eb](https://github.com/ferensz/technitium-sync/commit/99686eb4b7292a8cabdaea2c2bf25e8b7c11c359)) - [@ferensz](https://github.com/ferensz)
- (**takeover**) establish replacement addresses before cleaning up takeovers - ([70a0b84](https://github.com/ferensz/technitium-sync/commit/70a0b8424331b0ab205e08fcf41178fed2fa5c99)) - [@ferensz](https://github.com/ferensz)
- (**webapp**) describe preview application as a fresh sync - ([f19432a](https://github.com/ferensz/technitium-sync/commit/f19432a9e04a65426164c53cc0954f84bf880bb5)) - [@ferensz](https://github.com/ferensz)
#### Documentation
- recommend one DNS sync writer per cluster scope - ([2d587eb](https://github.com/ferensz/technitium-sync/commit/2d587eb7ce1bf28c706ed031d5981983738d638b)) - [@ferensz](https://github.com/ferensz)
- replace broken badges with screenshots in the README - ([17ae073](https://github.com/ferensz/technitium-sync/commit/17ae073ecd666c635a1a367438d9883205798411)) - [@ferensz](https://github.com/ferensz)

- - -

## [v0.3.1](https://github.com/ferensz/technitium-sync/compare/436facb2218e5285abe7f53851fa6468709e3247..v0.3.1) - 2026-12-04
#### Bug Fixes
- (**webapp**) keep record names readable in narrow windows - ([8c8693d](https://github.com/ferensz/technitium-sync/commit/8c8693dd9f02d9fa7a4c7106d2f83b91805e9501)) - [@ferensz](https://github.com/ferensz)
#### Documentation
- add marketplace screenshots - ([b70d661](https://github.com/ferensz/technitium-sync/commit/b70d661dc3c971cb0612b7a04c23cd9710ceea38)) - [@ferensz](https://github.com/ferensz)
- add nginx-ui plugin registry badges to README - ([436facb](https://github.com/ferensz/technitium-sync/commit/436facb2218e5285abe7f53851fa6468709e3247)) - [@ferensz](https://github.com/ferensz)
#### Build system
- add make screenshots for the marketplace images - ([c6e17cb](https://github.com/ferensz/technitium-sync/commit/c6e17cb0f85cc205cf62817a32bdaa5578fbaf30)) - [@ferensz](https://github.com/ferensz)
#### Continuous Integration
- list the screenshots in the self-hosted catalog - ([ddf9c33](https://github.com/ferensz/technitium-sync/commit/ddf9c336318e3d631073654554df19ed3d61ecef)) - [@ferensz](https://github.com/ferensz)

- - -

## [v0.3.0](https://github.com/ferensz/technitium-sync/compare/4b7037ea9606000047808d26d0fe14f71164259b..v0.3.0) - 2026-12-04
#### Features
- new Technitium-inspired sync icon - ([4b7037e](https://github.com/ferensz/technitium-sync/commit/4b7037ea9606000047808d26d0fe14f71164259b)) - [@ferensz](https://github.com/ferensz)

- - -

## [v0.2.0](https://github.com/ferensz/technitium-sync/compare/ff2f2860953aeea711a380f65434881b5d4935f2..v0.2.0) - 2026-12-04
#### Features
- (**takeover**) keep takeover requests until applied and adopt same-address records - ([7f14466](https://github.com/ferensz/technitium-sync/commit/7f144666cadd3152827ddaa5e68ef67fe1afa7f4)) - [@ferensz](https://github.com/ferensz)
#### Build system
- set up cocogitto for conventional commits and changelog - ([0a7b621](https://github.com/ferensz/technitium-sync/commit/0a7b62181a22d7197f3df484fed7087e06f5b9a8)) - [@ferensz](https://github.com/ferensz)

- - -

Changelog generated by [cocogitto](https://github.com/cocogitto/cocogitto).