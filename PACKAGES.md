# Versioned plugin packages

Publish a stable semantic-version GitHub Release with one archive for each supported host named `<plugin>_<version>_<goos>_<goarch>.zip`, and one `<archive>.sha256` companion containing its SHA256 hex digest. The daemon selects the exact release-version/host suffix, then checks that the package ID and version match the filename and manifest. Install accepts a canonical `https://github.com/owner/repository` URL and optional release tag. No source compilation or installation scripts execute during installation.

The archive root contains `manifest.json`, its declared executable entrypoint, optional bundled icons, and optional bundled UI resources. The manifest uses the SDK schema/protocol and declares daemon version compatibility (`naviserverRange`), platforms, server types (or `providerBindings`), configuration, `portAllocations`, and capabilities. Paths must be relative, normalized POSIX paths and cannot contain backslashes, colons, traversal (`..`), or symlinks. Package limits are 256 MiB downloaded, 512 MiB expanded, 10,000 entries, and a 2 MiB release API response. Entry files are extracted with executable permission for portable native binaries.

SHA256 detects corruption; an author-controlled checksum is **not author authentication**. Installed native plugins execute with daemon permissions, so administrators must trust the repository and author before installation.

The daemon validates `naviserverRange` against release builds before activation. Existing plugin-managed server instances are not stopped automatically during package updates or removal; compatibility or configuration downgrades are not automatic. Neither package rollback nor plugin reconnection promises game survival across daemon shutdown.

## Screen bridge

Declare each `ui` contribution's `id`, `title`, `scope` (`global`, `server`, or `create`), relative HTML `path`, optional `typeId`, and `operations` method allowlist. Declare each method in manifest `operations` with matching `scope` and required permission (`admin` for `global`/`create`, `console` or `power` for `server`).

HTML assets are framed in an opaque-origin `sandbox="allow-scripts"` iframe. Do not expect access to the host document, cookies, frontend dependency injection, or direct authenticated fetch. Register a `message` listener; accept initialization only from `event.source === parent` and `event.data.type === 'naviserver:init'`. Take `event.ports[0]`, send `{type:'naviserver:ready'}` through that port, then submit `{type:'naviserver:rpc',id:'unique-request-id',method:'declared.method',params:{}}`. The host responds `{id,result}` or `{id,error}` and may send `{type:'naviserver:busy',busy:boolean}` while parent actions are in flight.

For `scope: "create"` screens, the SDK provides `RenderCreateHTML` (with `CreatePageSpec`) and the embedded `NaviCreateBridge` JS helper (`connect`, `rpc`, `draft`, `setStatus`, `choices`). Creation screens propose drafts via `NaviCreateBridge.draft(valid, data)` (`CreationDraft {name, version, configuration}`); the host owns consent presentation, schema validation, port allocation, and submission. Screens must acknowledge readiness within ten seconds; missing assets or an unresponsive bridge fail closed in the UI.

Example using raw `MessageChannel`:

```js
window.addEventListener('message', event => {
  if (event.source !== parent || event.data?.type !== 'naviserver:init') return;
  const bridge = event.ports[0];
  if (!bridge) return;
  bridge.postMessage({type:'naviserver:ready'});
  bridge.onmessage = ({data}) => { /* handle naviserver:busy and correlated {id, result, error} */ };
  // bridge.postMessage({type:'naviserver:rpc',id:'request-1',method:'example.read',params:{}});
});
```
