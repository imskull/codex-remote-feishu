# Local formula image runtime

> Type: `general`
> Updated: `2026-12-14`
> Summary: Render formula content and image height at one-fifth scale while retaining the Lark card-width canvas.

After a successful install, packaged-install or local-upgrade, the launcher
automatically provisions the optional formula runtime using the host's Node.js
and npm. Invalid or failed installation attempts do not download dependencies.
The daemon may already be running when provisioning completes; each message
locates the runtime anew, so the next message can render without a restart.
Provisioning failures emit a diagnostic and
preserve an existing runtime; messages retain their raw formula text when image
rendering is unavailable. Provisioning never changes daemon credentials.

For repository builds, run `node scripts/mathimage/provision.cjs` once. The
runtime lives in the OS user cache under `codex-remote/mathimage-v1`. Override
`CODEX_REMOTE_MATHIMAGE_RUNTIME` to select another directory. An offline sidecar
directory named `mathimage` next to the executable takes precedence over cache.

`node scripts/mathimage/package-runtime.cjs dist` builds a native runtime archive
containing Node, pinned npm dependencies, helper and Chromium. The math image
runtime workflow builds Windows amd64, macOS amd64/arm64 and Linux amd64/arm64
archives. Production/tracker releases and dev-latest publishing call the reusable
runtime workflow after publishing the base assets, passing the exact build
commit and destination release tag. Manual runtime dispatch can specify a ref
and an existing release tag; an empty tag produces workflow artifacts only.
This avoids relying on release events from GitHub's workflow token. Extract the archive next to
the executable for an offline install. Linux also requires Chromium system
libraries; provisioning does not elevate privileges or install system packages.

Rendering uses KaTeX 0.16.22 and Playwright 1.56.1 with its pinned Chromium build.
No network access or dependency downloads occur during message sending. Source
is passed over stdin, limited to 8 KiB per formula and 64 formulas per batch.
The renderer rejects unsupported commands, unsafe trusted commands, excessive
expansion and images larger than 3200 by 2400 physical pixels. A 15 second batch
deadline closes Chromium; forced cancellation kills the process tree.

Lark renders markdown images as full-width blocks, including images originating
from inline formulas. Inline-source formula images occupy a separate line in
the card: native inline images are unavailable, and Lark strips raw HTML image
tags. Every PNG therefore has a white canvas at least 580 CSS
pixels (1160 physical pixels at 2x), preventing a tiny expression from scaling
up to fill the card. Formula content and canvas height use one-fifth of the
previous scale: display math uses 4px text, 1.6px padding and centering; inline
math uses 3.2px text, 0.8px padding and left alignment. The minimum canvas width
stays unchanged so Lark does not enlarge the reduced formula again. PNG pixel
rounding can slightly affect the height ratio. Width is bounded at 1600 CSS
pixels. The runtime marker is a SHA256
fingerprint of the dependency lock and rendering helper, so renderer fixes
invalidate existing runtime caches and install/upgrade reprovisions them.

Run real PNG and cancellation checks after provisioning:
`CODEX_MATHIMAGE_SMOKE=1 go test ./internal/mathimage -v` (set the environment
variable using the platform's shell syntax).
