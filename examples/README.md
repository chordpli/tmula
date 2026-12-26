# Examples

What to type, and what is wrong with the two servers:
[Guide](../docs/guide.en.md#examples) · [가이드](../docs/guide.ko.md#예제)

| Path | What it is |
|---|---|
| `imports/shop-access.log` | the log of the shop in `tmula demo` |
| `imports/*.openapi.yaml`, `imports/shop-session.har` | the other kinds of files that tmula reads |
| `shop/scenario.yaml`, `ticketing/scenario.yaml` | journeys written by hand |

The servers are in [`server/examples`](../server/examples). `make shop` and `make ticketing`
start them.
