# Girvi SDK

Everything needed to write a plugin for [Girvi](https://girvi.app), a pawn-shop app: the contract, a Go SDK, the
`girvi` command, which makes, builds and tests plugins, and an MCP server so an AI assistant can do the same.

A plugin is a small add-on that acts when a loan or payment is saved: posts it to a webhook, texts the customer,
exports it to accounting. It is a WebAssembly module that Girvi runs in a sandbox, so it cannot read files or
Girvi's records, and can reach only the hosts its manifest names. Shops install a plugin from a file, see what it
may do, approve it, and turn it on per firm.

> **Status:** `girvi/v1` is new and not yet frozen. Releases are `v0.0.x` for now, and the contract may still change
> between them.

## Contents

| Path | What it is |
|---|---|
| [`plugin/contract/CONTRACT.md`](plugin/contract/CONTRACT.md) | The `girvi/v1` contract: manifest, exports, host functions, outcomes, limits, events. Start here. |
| [`plugin`](plugin) | The Go SDK. Handlers are ordinary functions; `plugin/plugintest` is a fake host for `go test`. |
| [`plugin/contract`](plugin/contract) | The contract as Go: limits, the host module, samples, and what a plugin is given of an event. Girvi imports it. |
| [`plugin/contract/plugin.schema.json`](plugin/contract/plugin.schema.json) | JSON schema of `plugin.json`, for editor completion. |
| [`plugin/contract/fixtures`](plugin/contract/fixtures) | A sample of every event, as Girvi sends it. |
| [`plugin/manifest`](plugin/manifest) | Reads and checks `plugin.json`, bundles and their imports, and which hosts a plugin may reach, with Girvi's own rules. |
| [`plugin/sandbox`](plugin/sandbox) | Girvi's plugin runtime: host functions, limits, deadline, what counts as an answer. Girvi runs plugins with it. |
| [`plugin/harness`](plugin/harness) | The same runtime with storage in memory and scripted HTTP, so a test sends nothing. Used by `girvi plugin test`. |
| [`plugin/registry`](plugin/registry) | The plugin catalog Girvi reads under Plugins, Browse (`index.json`), and its rules. [girvi-registry](https://github.com/anant-barlota/girvi-registry) is the official catalog. |
| [`examples/follow-up`](examples/follow-up) | An example that uses every capability: all events, scheduled calls, storage, customer details, a fixed host and a URL setting, every kind of setting and outcome. |
| [`cmd/girvi`](cmd/girvi) | The `girvi` command: `girvi plugin new`, `validate`, `build`, `test`; `girvi registry check`; `girvi contract`; `girvi version`; and `girvi mcp`, the same as MCP tools for an AI assistant. |
| [`plugins/webhook`](plugins/webhook) | The official webhook plugin, `girvi/webhook`: posts loan events as signed JSON to a URL each firm chooses. A complete example. |

## Write a plugin

You need Go 1.27.4 or later.

```sh
go install github.com/anant-barlota/girvi-sdk/cmd/girvi@<version>

girvi plugin new ./sms --id your-name/sms
cd sms
go test ./...                    # the handler, natively
girvi plugin build               # dist/sms-0.1.0.zip, the bundle to install
girvi plugin test                # run it in the sandbox against a sample event
```

`new` makes a plugin that builds and passes its tests as it is. Then:

1. **Edit `plugin.json`**: the events it hears, the customer details it needs, the hosts it may reach, and its
   settings form, a JSON Schema. Unknown fields are refused, so a typo is caught at once, and editors check the file
   as you type through its `$schema`. `girvi plugin build` writes `settings_gen.go`, a Go `Settings` struct, from the
   settings, so the code always matches them.
2. **Edit `handler.go`**:

   ```go
   func handle(h plugin.Host, in plugin.Input) plugin.Outcome {
       s, err := ReadSettings(in) // the Settings struct generated from plugin.json
       if err != nil {
           return plugin.Failed(err.Error())
       }
       e, err := in.LoanCreated()
       if err != nil {
           return plugin.Failed(err.Error())
       }
       resp := h.HTTP(plugin.Request{Method: "POST", URL: s.URL, Body: body(e)})
       switch {
       case resp.Error != "" || resp.Status >= 500:
           return plugin.Retry(300, "the receiver is unavailable")
       case resp.Status == 401:
           return plugin.Blocked("check the token in the settings")
       case resp.Status >= 400:
           return plugin.Failed(fmt.Sprintf("refused (HTTP %d)", resp.Status))
       }
       return plugin.OK("")
   }
   ```

   The plugin decides every outcome: `ok`, `failed` (never works), `blocked` (a setting needs fixing) or `retry`.
   Girvi records it and does what it says.
3. **Test the logic** with `go test`, using `plugintest.New()` as the host and `plugintest.Event(t, plugin.EventLoanCreated,
   Settings{URL: "https://example.com/hook"})` as the input.
4. **Test the build** with `girvi plugin test`. It runs the real `.wasm` in Girvi's own runtime (package `sandbox`),
   so imports, limits and answers are handled exactly as Girvi does. Storage is in memory, and network requests are
   not made: they are answered from `--respond` and listed, so nothing is sent. The first line names the runtime
   version; Girvi shows the one it uses on its Plugins screen, and the same version behaves the same.

   ```sh
   girvi plugin test --event payment.received --set url=https://example.com/hook --respond 503
   girvi plugin test --kind test             # as the Send test button sends it
   girvi plugin test --json                  # everything, for scripts
   ```

5. **Install** the zip from Girvi's Plugins screen and approve it.

### With an AI assistant

`girvi mcp` is an MCP server with the same abilities: `read_contract`, `new_plugin`, `validate_plugin`,
`build_plugin`, `test_plugin` and `publish_plugin`. Add it to a client, for example Claude Code:

```sh
claude mcp add girvi -- go run github.com/anant-barlota/girvi-sdk/cmd/girvi@<version> mcp
```

Then ask for a plugin in plain words. The assistant reads the contract, makes the plugin, and builds and tests it
until it passes; tests never send anything over the network.

### From a checkout of this repository

To work on the SDK itself, build the command from a checkout and point new plugins at it:

```sh
git clone https://github.com/anant-barlota/girvi-sdk && cd girvi-sdk
go build -o ~/bin/ ./cmd/girvi
girvi plugin new ~/sms --id your-name/sms --sdk "$PWD"
```

For the MCP server, pass the checkout as `sdk` when calling `new_plugin`.

### Other languages

Any language that compiles to a WASI preview 1 reactor module with the exports and imports in the contract can
be used. Go is the only one with an SDK.

## Release it

Tag a version that matches `version` in `plugin.json`, and use the shared workflow:

```yaml
# .github/workflows/release.yml
on:
  push:
    tags: ['v*']
jobs:
  release:
    uses: anant-barlota/girvi-sdk/.github/workflows/release-plugin.yml@<commit>
```

It builds the bundle with the same SDK version your plugin uses and publishes the zip and its SHA-256 as a GitHub
Release. Give the zip to whoever will install it, or list it in the
[plugin catalog](https://github.com/anant-barlota/girvi-registry) so it shows under Plugins, Browse:

```sh
git clone https://github.com/<you>/girvi-registry   # your fork of the catalog
girvi plugin publish --repo <you>/<plugin-repo> --index girvi-registry/index.json --license MIT
```

`publish` downloads the released bundle, checks it is the version in `plugin.json`, and adds it to `index.json`
with its SHA-256, size and what it asks for. Open a pull request with that change.

## Official plugins

Official plugins (ids `girvi/...`) live in [`plugins/`](plugins), each its own Go module that requires a released
SDK. Every pull request tests them against the SDK in that pull request. To release one, set `version` in its
`plugin.json` and push the tag `<name>/v<version>` from `main`; the bundle appears as a GitHub Release here.

## What Girvi does about a plugin you did not write

- **Approval is for one file.** A user sees what a plugin is told, given and can reach, and approves that exact
  bundle. Different code under the same id must be approved again, starts off everywhere, and gets none of the old
  code's secrets.
- **A sandbox, not trust.** No files, environment or database. Network only to the hosts in the manifest, checked
  against the address actually connected to, so a plugin cannot reach the computer or the shop's network unless the
  user typed that address. Memory, time, storage and wake-ups are capped.
- **Customer details on request only**, and shown to the user at approval.
- **Saving a loan never waits for a plugin.** Events are recorded with the change and delivered after it.

## License

MIT. See [LICENSE](LICENSE).
