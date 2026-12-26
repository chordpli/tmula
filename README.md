# tmula

**What breaks first when your site gets busy? And is it the crowd, or a bug?**

Give tmula an access log. It sends visitors down your users' real paths, turns up the
load, and tells you which step breaks first, and whether the crowd broke it or it was
already broken.

[한국어](README.ko.md) · [Guide](docs/guide.en.md) · [Examples](docs/guide.en.md#examples)

![The answer of tmula: POST /checkout breaks first, and it is the load](docs/images/result.en.png)

## Try it

```bash
curl -fsSL https://raw.githubusercontent.com/chordpli/tmula/main/install.sh | sh
tmula demo
```

This opens a small shop with three planted faults on your machine. tmula learns its
visitors from its access log, sends them for about a minute, and answers:

```
POST /checkout breaks first, at 4.8× your busiest minute.

From about 35 requests/s on, 4 in 10 requests failed, mostly with 503. At the
pace of the people in your log, that is about 258 of them at once. With one
visitor at a time it worked all 12 times, before and after. So it's the load,
not a bug. Separately, POST /cart has a bug that has nothing to do with load: it
fails about 1 in 12 times, even alone. GET /product/{id} has one, too.
```

The numbers differ from computer to computer, and a little from run to run.

macOS and Linux, on Intel and ARM. The installer downloads a single program, compares it with
its published checksum, and needs nothing else. If your shell does not find `tmula`, add
`~/.local/bin` to your `PATH`; the installer prints the line.

On Windows, or if you prefer a container, run `docker compose up` in a copy of this repository
and open <http://localhost:8080>.

## Your own server

```bash
tmula access.log                                  # what do my visitors do? Sends nothing
tmula access.log --target http://localhost:3000   # test a copy of my server with them
tmula                                             # the same in the browser
```

**The log** can come from nginx, Apache, Caddy, Traefik, an AWS Application Load Balancer or
CloudFront, or have one JSON object per line. `.gz` is fine. It stays on your machine.

**The target** is a test copy of your server, never the one your customers use. The
requests are real: `POST /checkout` places an order. Leave a step out with
`--skip "POST /checkout"`.

**What people typed is not in a log**, and neither is their login. Copy such requests from
the network tab of your browser ("Copy as cURL") into a file and add
`--curl requests.txt`. If you use tmula in the browser, paste them right there.

No log yet? An OpenAPI document (`tmula openapi.yaml`), a recording of your browser
(`tmula session.har`) or a single address (`tmula run --get /health --target …`) work as well.
Only a log tells how your visitors move and how busy it gets, though.

## How it tells load from a bug

| | What happens | What it shows |
|---|---|---|
| 1 | One visitor at a time walks through every step. | A step that fails for everybody. tmula stops here and says why. |
| 2 | More and more visitors, up to ten times the busiest minute in the log and at least 50 requests per second. | The step that gives way first, and at which load. |
| 3 | The server recovers. The visits that failed walk again, one at a time. | Fine now? Then it was the load. Fails again? Then it is a bug, unless it worked before and never does now: then the server has not recovered, or something is used up. |

If the evidence is not enough for either, tmula says so instead of guessing.
[How it decides](docs/guide.en.md#how-it-decides)

## In a pipeline

Write the journey to a file once, so that no log ends up in your repository. Then test
every change against the load it has to hold:

```bash
tmula init access.log --target http://localhost:3000 --out journey.yaml
```

```yaml
- uses: chordpli/tmula@v0.1.0
  with:
    scenario: journey.yaml
    target: http://localhost:3000
    peak: 100
```

The job fails if something breaks below 100 requests per second, if a step keeps failing even
for one visitor, or if there is no answer. What tmula says is on the page of the workflow.
[More about CI](docs/guide.en.md#in-a-pipeline)

## What it does not do

- **Send anything you did not ask for.** It only talks to the target. Before a server
  outside your machine or your private network gets any load, it asks. Ctrl-C stops at once.
- **Phone home.** No account, no telemetry. Results stay in a folder on your machine,
  without passwords and tokens.
- **Replace k6, Locust, Gatling or JMeter.** They script any load you can think of and
  scale further. tmula answers one question, and you don't write a script for it.

## Develop

```bash
make build    # one binary with the console inside; needs Go 1.26, nothing else
make test
make help     # everything else
```

The console is in `web/` (React, Node 22.12 or newer; `make web` rebuilds it), the rest is
Go in `server/`. [What is where](docs/guide.en.md#what-is-where)

## License

Apache-2.0, see [LICENSE](LICENSE).
