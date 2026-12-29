# Connect a quota bridge

The status bar and agent dispatch view can read usage from a service you run.
The bridge is optional. Its readings are shared across **all workspaces on
this server**. Publish only aggregate percentages suitable for every workspace
member. Leave it disabled for unrelated tenants.

## Configure the server

Set `MULTICA_QUOTA_BRIDGE_URL` to the complete snapshot URL, for example
`https://quota.example.org/v1/snapshot`. Optionally set
`MULTICA_QUOTA_BRIDGE_TOKEN` in your server's secret store. Restart the API.
Keep credentials out of URLs, client configuration and source control.

For a runtime routed to a differently named quota account, set
`MULTICA_RUNTIME_QUOTA_ACCOUNTS` to a JSON object assigning runtime providers
to the sanitized account IDs shown by the server quota adapter, for example
`{"freehand":"custom-2"}`. The same mapping supplies dispatch allowance and
resource-wait scheduling. Custom IDs are positional; keep the adapter account
order stable and verify the displayed account after any gateway configuration
change. An absent or stale mapped account cannot satisfy a quota subscription.

The server sends a GET request with `Accept: application/json` and, when set,
`Authorization: Bearer <token>`. It sends no workspace or user identifiers.
Use HTTPS for remote endpoints. HTTP is available for local services.
Redirects, URL credentials and fragments are rejected. Respond with HTTP 200
and a single JSON object within five seconds and 1 MiB.

## Return an aggregate snapshot

Send one entry per provider. An empty `accounts` array means no readings.
For example, a provider with 37% used in five hours and 56% left this week
can send the following response.

```json
{
  "accounts": [
    {
      "provider": "codex",
      "read_at": "2030-01-01T00:00:00Z",
      "windows": [
        { "name": "5h", "used": 37, "resets_at": "2030-01-01T05:00:00Z" },
        { "name": "weekly", "remaining": 56 }
      ]
    }
  ]
}
```

- A nonempty `provider` is required. Recognized IDs include `claude`, `codex`,
  `copilot`, `gemini`, `opencode-go`, `opencode-zen-free`, `hermes`, `pi`, `openai`,
  `anthropic`, `deepseek`, `mistral` and `ollama`. Other IDs appear as `custom-N`
  based on their position. Use recognized runtime IDs for dispatch matching.
- Supply `used` or `remaining` as a percentage from 0 to 100. If both are
  present, they must sum to 100. Missing, contradictory or out-of-range
  readings show as unknown. A real zero remains distinct from missing data.
- The tightest allowance is the smallest remaining percentage across metered
  text windows. Set `aside: true`, `unlimited: true` or `text: false` to exclude
  a window. Use short period labels such as `5h`, `weekly` or `month`. Unrecognized
  labels appear as `Window N`. Optional timestamps use RFC 3339.
- An account with a nonempty `error` string is marked unavailable. The API
  discards its text, account names, plan names and other unrecognized fields.
  Omit these fields and all personal data from the snapshot.

## Refresh and compatibility

The API returns normalized windows in the existing top-level `accounts` array,
with `source` set to `bridge` and fetch status in `providers.bridge`. The server
caches a successful reading for 60 seconds and errors for 15 seconds. The
first failed refresh retains a stale copy. A subsequent failure clears it.
Changing the URL or token prevents reuse of the previous cached reading.

An explicit bridge takes precedence over the legacy Magpie gateway, even
during an outage. Removing the bridge URL restores the legacy gateway if
configured. StepFun cost data and workspace-specific Antigravity daemon
reports remain independent.

Run `cd server && go test ./internal/agentquota` to exercise the adapters with
synthetic data and local HTTP test servers.
