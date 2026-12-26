# tmula guide

[한국어](guide.ko.md) · [Back to the README](../README.md)

For most tests you need the first two sections. The rest is for looking things up.

- [From a log to an answer](#from-a-log-to-an-answer)
- [How it decides](#how-it-decides)
- [What it learns from a log](#what-it-learns-from-a-log)
- [Scenario files](#scenario-files)
- [Signing in](#signing-in)
- [In a pipeline](#in-a-pipeline)
- [The console on a server](#the-console-on-a-server)
- [Other kinds of load](#other-kinds-of-load)
- [The HTTP API](#the-http-api)
- [Safety and privacy](#safety-and-privacy)
- [When something is in the way](#when-something-is-in-the-way)
- [Examples](#examples)
- [What is where](#what-is-where)

## From a log to an answer

You need an access log and the address of a server that may be put under load: a test
copy of the one that wrote the log. `tmula` opens all of this in the browser; below are the
commands that do the same.

### 1. Look

```bash
tmula access.log
```

This shows the steps of your visitors, how many of them get to each one, and what was
left out of the log. Nothing is sent until the command has a flag that is about a run, such
as `--target` or `--peak`. In the browser it looks like this:

![What tmula has learned from a log, next to the target and the load](images/review.en.png)

### 2. Fill in what a log does not have

An access log says that somebody sent a `POST /cart`, but not what was in it, and not who
was logged in. Servers usually refuse such an empty request. So borrow real ones:

1. Open your site in the browser, open the developer tools and go to the network tab.
2. Do what a visitor does: log in, put something in the cart.
3. Right-click each of these requests, "Copy as cURL", and paste them into a file, one
   after the other. You can also copy all of them at once.

```bash
tmula access.log --target http://localhost:3000 --curl requests.txt
```

Each request fills in the step with the same method and path. The login in it, a cookie or
an `Authorization` header, goes along with every step. All visitors then share this login
and can get in each other's way, with one cart for everybody for example. tmula says so when
that may be the reason. Give every visitor a login of their own then: see
[Signing in](#signing-in).

Steps you would rather not test, or not trigger, are left out with
`--skip "POST /checkout"`. Visitors then go on to whatever came next.

### 3. Run

```bash
tmula access.log --target http://localhost:3000
```

By default the load climbs to ten times the busiest minute of your log within 40 seconds,
but at least to 50 and at most to 1,000 requests per second. `--peak 200` and `--for 2m`
change that. Ctrl-C stops the run and shows what was found so far.

### 4. Read the answer

![A result in the console](images/result.en.png)

The first line is the answer.

| It says | It means |
|---|---|
| **POST /checkout breaks first, at 4.8× your busiest minute.** | Up to there it works. The sentence below says whether the load is to blame. |
| **Nothing broke up to 10× your busiest minute, but GET /items/{id} has a bug.** | It fails for a single visitor too. More servers won't help. |
| **It held. Nothing broke up to 10× your busiest minute.** | That is how far the load went. It says nothing about more. |
| **POST /login doesn't work even for one visitor, so no load was sent.** | Usually a body or a login is missing. Below it is what the server said. |
| **Nothing broke up to 10× your busiest minute, but the server refuses POST /orders about 1 in 3 times (422).** | The load is not to blame. Mostly the request is: a login has run out, for example, or a value is wrong. |
| **This computer was too busy to tell.** | It stood still in the meantime, so the server may be innocent. Close other programs and run it again. |

Below it are the next steps, then every step of the journey with its requests, failures and
times, and one example of everything that went wrong, with the time to look for in your
server log.

### 5. Fix it and compare

Run the same command again, or press "Run again" in the console. Journey, visitors and load
stay the same. The console then offers to compare the two results.

## How it decides

### The three parts of a run

1. **Alone.** One visitor after the other walks the journey, until every step was tried
   about five times or 15 seconds are over. This shows what "normal" is. If a step fails
   three times and never works, the run ends here: nobody would get past it, so a crowd
   would test nothing.
2. **The crowd.** Visitors arrive at random moments, more and more of them. The load at the
   top is held for half as long as the climb took, unless something has clearly broken by
   then. If trouble has only just begun, it is held a few seconds longer.
3. **Alone again.** tmula waits until the server has recovered. Then the very visits that
   went wrong walk once more, one at a time, in turns with visitors who have never come
   before, until the cause is settled or 30 seconds are over.

### What "broken" means

A step is broken when at least 5% of its requests go bad for two seconds or longer. Bad is
an error, no answer within 10 seconds, an answer that breaks off, being sent to the login
page, or an answer that takes three times as long as it does for a lone visitor and at least
200 ms longer.

Trouble that passes within eight seconds, while the load stays the same, was only a pause:
the answer mentions it. If it takes longer and passes, the answer says how long it lasted.

The step that gave way *first* is the answer. What comes after it often only suffers from
it: a visitor who got an error is not counted for the steps behind it.

### Load or bug

| | Alone, before | In the crowd | Alone, after |
|---|---|---|---|
| The load | fine | bad | fine |
| A bug | bad | just as bad | bad |
| Both | bad | much worse | bad |
| It did not recover | fine | bad | bad |

A few tries prove nothing by themselves: a bug that hits one visitor in twelve is easily
missed five times in a row. So tmula weighs how likely the numbers are under each
explanation, and names one only when it is at least 20 times as likely as the other.
Otherwise it says that it is not settled, and how many more tries would settle it.

An answer like 401, 404 or 422 is no sign of a bug. The server refuses the request, mostly
because something is wrong with it: a login that has run out, an id that this server does not
have, a body it does not accept. tmula then says so, and what the server said. If the same
visits get through when they send the same again, nothing was wrong with them, and it is a bug.
Sometimes it could be either, and tmula says that: where visitors send something new each time,
such as `{{uuid}}` or `{{.visitor}}`, and where an earlier one may have been in the way, because
all of them send the same or share a login.

If only certain addresses fail, `/items/113` for example, it names them. The rest of the step is
judged without them, so if it breaks under load as well, the answer says both. If an address
worked at first, it is one of two things. Either the run has used something up, like the last
piece of a product: fill it up and run again. Or the load cut an order short, and what is left
of it has been in the way ever since. Then there is something to fix besides the load.

It also finds bugs that depend on who comes: those very visits go wrong again, and others don't.

### What the numbers mean

- **Requests per second** is what the server gets. If a visitor follows a redirect, that is one
  more.
- **4.8× your busiest minute** compares that with the busiest 60 seconds of your log. Followed
  redirects do not count here, because they bring no more visitors. Without a log there is
  nothing to compare with, and only the first number is shown.
- **About 258 people at once** is the same load in people, at the pace of those in your log.
  tmula's own visitors pause for less than a second between two steps, so far fewer of them
  are on their way at a time. For the server that makes no difference, unless it holds
  something open for every visitor, like a WebSocket.

### What it cannot know

- It sees the server from outside: that the checkout waits, not what for.
- Your computer sends the load. If it stands still for a moment, times get longer. tmula
  notices, takes that time off and says so. If a fifth of the run is lost that way, it no
  longer goes by times at all, only by errors. Best leave the computer alone during a test.
- An error that comes with the status 200 looks like a success. Take something out of the
  answer with `extract` that only a good one has: if it is missing, the step counts as failed.
- The target should resemble the real server. Ten times the load on a laptop says little
  about ten times the load in production. Which step gives way first often carries over.

## What it learns from a log

**Formats.** nginx and Apache (common, combined, and with additions at the end), Caddy,
Traefik, AWS Application Load Balancer, CloudFront, and any log with one JSON object per
line. `.gz` is read as it is. If the format is not recognized, tmula shows the line it
stumbled over.

**Sites.** If there are requests to several sites in the log, tmula learns the journey on
the one that people use most, and says which one that is. `--site api.example.com` takes
another. The names of one site, with and without `www.` for example, count as one. In a HAR
recording it is the site you opened first.

**Visits.** Requests from the same address and browser belong to the same visit until there
is a pause of 30 minutes. If the log has a user or a forwarded address, that is used.

**Steps.** Addresses that only differ in a value become one step: `/items/104` and
`/items/107` are `GET /items/{id}`. The visitors of a test ask for the same addresses as
those in the log, just as often, up to 1,000 different ones for each step. With more than 30
steps the rarest are left out.

**Ways.** How often visitors went from each step to the next, and where they left.

**Left out:**

- images, scripts, styles and fonts, health checks, crawlers and scanners
- requests that never worked
- requests that delete something or close an account, like `DELETE /items/104` or
  `POST /member/withdraw`: a test should not empty your test server. tmula doesn't recognize all
  of them, so leave out others, such as `POST /cart/empty`, with `--skip`
- links that work only once, and values that look like a secret, such as `?token=…`
- e-mail addresses and phone numbers in a path; the visitors of a test ask for
  `someone@example.com` and `010-0000-0000` instead

You see how many requests of each kind there were. The "technical requests" are redirects,
`HEAD`, `OPTIONS` and links that work only once.

**What was already failing** while the log was written is shown before anything is sent.

It is read on your machine and never leaves it. Only if you use a console on a server, the
log goes to that server. Of a file over 512 MB the browser reads the end; the command line
reads all of it, up to two million requests.

**Where this has limits.** If a proxy hides the addresses of the visitors, their order is
guesswork, and tmula says so. GraphQL is a single step, because every request goes to the
same address. Names in a path (`/users/kim`) stay in the scenario, so look through a file
before you pass it on.

## Scenario files

A scenario is the journey as a file: to correct it, to keep it with your code, or to write
one when there is no log.

```bash
tmula init access.log --target http://localhost:3000 --out journey.yaml
tmula run journey.yaml
```

`init` also takes these:

- **An OpenAPI document.** It has neither the order in which people go nor the ids that
  exist. So check the order. A step with `{…}` in its address is on the list under `skip`: put
  a real value there and take the step off the list. A copied request for it (`--curl`) does both.
  If the document names a server with a path, like `https://api.example.com/v1`, every step
  begins with that path, whatever the `--target` is.
- **A HAR recording.** It has bodies and logins, so everybody comes with the login of the
  recording. Don't commit a file made from one.

Steps that delete something or close an account are on the list under `skip`, too: `DELETE`, and
those with a name like `POST /account/close` or `POST /member/withdraw`. tmula doesn't recognize
all of them, so add others, such as `POST /cart/empty`, yourself.

With `--curl requests.txt`, `init` fills in a file the way a run does, your login included. A
step takes over the address of the copied request, unless the log has several for it: then
visitors go on asking for those. A file made from a log has the 50 most popular addresses of
each step; a run of the log itself uses up to 1,000.

### One step after the other

```yaml
target: http://localhost:3000
flow:
  - id: products
    request: GET /products
    extract: { productId: items.0.id }
  - id: product
    request: GET /products/{{.productId}}
    weight: 0.6
  - id: cart
    request: POST /cart
    body: { productId: "{{.productId}}", qty: 1 }
  - id: checkout
    request: POST /checkout
    body: { email: "{{.visitor}}@example.com" }
probe:
  peakRps: 100
```

| Key of a step | What it does |
|---|---|
| `id` | Its name. |
| `request` | Method and path. |
| `body` | What is sent: keys and values go out as JSON, a text as it is. |
| `headers` | Sent along. `Content-Type` is filled in from the body if it is missing. |
| `extract` | Takes values out of a JSON answer: `items.0.id` is the `id` of the first of the `items`. If the value is missing, the step counts as failed. |
| `weight` | The share of visitors who go on to the next step. The others leave; with `0` that is everybody. |
| `dependsOn` | A step further up that has to come before this one, whichever way a visitor comes. |

The path, `body` and `headers` may contain:

| | |
|---|---|
| `{{.productId}}` | a value taken with `extract` earlier in the same visit |
| `{{.visitor}}` | a name that no other visitor has, in this run or another; it stays the same from the sign-up to the end of the visit |
| `{{uuid}}` | a new random id for every request |
| `{{.token}}`, `{{.subject}}` | the login of this visitor, see [Signing in](#signing-in) |

A value that is nothing but a placeholder keeps its type: `body: { qty: "{{.qty}}" }` sends the
number 5 as 5. Everything else goes out the way you write it, so `0123`, `1.10` and `NO` need
no quotes. A placeholder that no earlier step can fill is an error before the first request.

Cookies need no attention: every visitor keeps theirs, like a browser.

### With branches

What `init` makes of a log has `graph`, `templates` and `start` instead of `flow`, because
real visitors don't all go the same way. `edges` say how often they went from where to
where; `templates` hold the requests, with `body` and `headers` as above.

```yaml
target: http://localhost:3000
start: list
graph:
  nodes:
    - { id: list, apiTemplateId: t_list }
    - { id: item, apiTemplateId: t_item }
    - { id: exit }
  edges:
    - { from: list, to: item, weight: 0.7 }
    - { from: list, to: exit, weight: 0.3 }
templates:
  t_list: { method: GET, path: /items }
  t_item: { method: GET, path: /items/104, seen: { /items/104: 12, /items/107: 5 } }
probe: {}
```

A step with `seen` asks for these addresses, as often as the numbers say. With a placeholder
in `path`, such as `/items/{{.itemId}}`, it asks for that instead.

### How hard to push

| Key of `probe` | Default | |
|---|---|---|
| `peakRps` | 50 | requests per second at the top; `--peak` |
| `crowdSeconds` | 40 | how long the climb takes; `--for` |
| `holdSeconds` | half of it | how long it stays there |
| `aloneSeconds`, `replaySeconds` | 15, 30 | the most the two parts with a lone visitor take |
| `patienceSeconds` | 10 | how long a visitor waits for an answer |
| `keepGoing` | `false` | send the crowd even if a step fails for everybody; `--keep-going` |
| `busiestRps`, `visitSeconds` | | taken from the log, only used to word the result |

`probe: {}` takes the defaults. Without `probe` you get one of the
[other kinds of load](#other-kinds-of-load); `--probe` adds it on the command line.

An unknown key is an error, so a typo does not go unnoticed. The remaining keys are `skip`
(the `id` of each step to leave out), `allow` (all hosts the run may talk to, that of the
target included), `seed` (another number picks other visits), `maxSteps`, `limits` and
`metrics`.

## Signing in

The easiest way is [`--curl`](#2-fill-in-what-a-log-does-not-have): everybody comes with the
login you copied. If you already have a token in a variable, `--auth-source env:TOKEN` sends
it in the `Authorization` header of every step, or only where a scenario file has `{{.token}}`.

If every visitor should have a login of their own, a scenario file says where it comes from.
`{{.token}}` is then the token of this visitor, `{{.subject}}` the name of the account.

A login that is already written in the steps can usually stay there. The visitor's token takes
its place in the `Authorization` header, and in every header or cookie that is there for a token
by its name, such as `X-Auth-Token` or `accessToken`. The cookies of their login go along by
themselves. A step that logs in with the same account every time doesn't turn a visitor into
somebody else.

Three things are up to you. If tmula notices one of them, the answer says so in a note. It goes
by the names of headers and cookies, and of what is in the address or the body. It may miss one,
so check all three even if there is no note.

- If your server knows people by a header or a cookie with another name, or by something in
  the address or the body, write `{{.token}}` there. As soon as one step says where the token
  goes, it goes nowhere else. So write it into every step that needs a login, and leave none of
  the old logins in the steps. If `Authorization` holds an API key and people are known by a
  cookie, write `{{.token}}` in the cookie, and the key stays.
- A session cookie in the steps only gives way to one with the same name that the login or the
  sign-up brings. If that brings nothing but a token, or with `pool`, `mint` and `exec`, which
  don't log in, delete the cookie, or put `{{.token}}` there if that is what the visitor's token
  is for.
- If a step logs in with the same account every time, but its address doesn't say so, leave it
  out: `--skip "POST /v1/enter"`. tmula may not know it for a login, and from there on every
  visitor may be that person.

### Accounts that log in

```yaml
target: http://localhost:3000
flow:
  - id: orders
    request: GET /orders
    headers: { Authorization: "Bearer {{.token}}" }
auth:
  strategy: login
  usersPattern: { subject: "user{{.userIndex}}", token: "pw-{{.userIndex}}", count: 500 }
  login:
    flow:
      - id: signin
        request: POST /login
        body: { username: "{{.username}}", password: "{{.password}}" }
probe: {}
```

- `usersPattern` makes up the accounts. `{{.userIndex}}` counts from 0, so these are `user0`
  to `user499`. `users: [{ subject: kim, token: secret }]` lists them instead, and
  `source: { file: accounts.csv, format: csv }` reads them from a file with the header
  `subject,token`. For a login, `token` is the password.
- Every visitor takes the next account. After the last one it starts over with the first. So
  have more accounts than visitors if the journey has something that each person can do only
  once, like a booking. The next run starts with the first account again, so delete the
  bookings before it.
- tmula finds the token in the answer by itself, in the body or in a cookie. If it doesn't,
  name it: `extract: { token: data.accessToken }` in the step, and
  `capture: { token: token }` next to `flow`.
- If a step of the journey needs the id of the visitor, write `{{.subject}}` there and take the
  id out of the answer to the login the same way. If it is in `user.id`, that is
  `extract: { userId: user.id }` in the login step and `capture: { subject: userId }` next to
  `flow`.
- The login is a part of the journey and is judged like any other step. It may well be the
  one that breaks first.
- With `scope: shared` a single login serves everybody. That is how servers talk to each
  other (OAuth2 client credentials).

### Accounts that sign up

```yaml
target: http://localhost:3000
flow:
  - id: orders
    request: GET /orders
    headers: { Authorization: "Bearer {{.token}}" }
auth:
  strategy: bootstrap-signup
  signup:
    flow:
      - id: register
        request: POST /accounts
        body: { email: "{{.visitor}}@example.com", password: "{{uuid}}" }
        extract: { account: id }
    capture: { subject: account }
    teardown:
      - id: remove
        request: DELETE /accounts/{{.subject}}
        headers: { Authorization: "Bearer {{.token}}" }
probe: {}
```

- `extract` takes the id of the new account out of the answer, and `capture` makes it
  `{{.subject}}`. tmula finds the token as above.
- tmula deletes an account only if it can tell that this run has made it. It can if the sign-up
  sends an e-mail address or a login with `{{.visitor}}` in it, which is new in every run. If
  your server also goes by something else, such as a phone number, put it there, too. If that
  stays the same, an account that was there before may be deleted. If the server doesn't take
  `{{.visitor}}` there, use `--keep-accounts`. A sign-up that names nobody counts if the server
  answers 201 (Created).
- Take the id of the account from the answer to the sign-up, or to a later request that sends
  the token from there.
- Every other account may have been there before, so it stays. The answer says how many there
  are and names up to three. That is what happens if the login or the phone number is the same
  in every run and only a name, a nickname, a device or a password is new, or if the id comes
  out of a list that doesn't show the new name next to it.
- A new address is not enough if the sign-up has no password, but sends a social id, a token, or
  a phone number and its code. Your server may go by that, and if it is the same in every run,
  whoever it belongs to may have an account already. Put `{{.visitor}}` there as well if your
  test server takes it: in the phone number, not in the code.
- A name like `user{{.userIndex}}` is the same in every run, so it only goes with
  `--keep-accounts`. Always use that if your server lends out accounts it has had before and
  still answers 201: tmula can't tell those from new ones, and would delete them.
- The request that deletes an account has to say which one. If `{{.subject}}` or `{{.visitor}}` is
  in the address, as in `DELETE /accounts/{{.subject}}`, you can use the login of an admin. In the
  body that is enough only at an address for admins, such as `POST /admin/users/delete`.
- `POST /account/delete` and `POST /member/withdraw` may delete whoever sends them, no matter whom
  the body names. Write `{{.token}}` there instead of the login of an admin.
- If a step looks for the id first, as `GET /admin/users?q={{.visitor}}` does, the answer has to
  show the value of `{{.visitor}}` next to the id. Otherwise the server may have ignored the `q`,
  and tmula leaves the account there.
- `DELETE /me` deletes whoever sends it, so write `{{.token}}` where the login goes. If your
  server knows people by a cookie, leave the login out: the cookie from the sign-up goes along by
  itself.
- If an admin has logged in before that, or if the token comes from a key or a refresh token that
  is written in the file, your server may take the visitor for somebody else. Then tmula sends
  `GET /me` first, and only deletes the account if the answer shows the visitor, by an e-mail
  address with `{{.visitor}}` in it, for example. It can't ask like that for a request such as
  `POST /member/withdraw`, so put a step like `GET /me` right before it, with the same headers.
- If your server knows people by a cookie, that of the visitor may belong to somebody else once the
  journey has logged in as them. So before `DELETE /me`, tmula asks with `GET /me` for each account
  that has got a cookie, and leaves it there if somebody else turns up. It can't ask for a request
  such as `POST /member/withdraw`, so always put a step like `GET /me` right before it. Without one,
  the account of that other person may be deleted.
- Before anybody comes, tmula makes two accounts and deletes them again. If it can't delete
  either of them, the run doesn't start, and you learn why. If they go with `DELETE /me`, it also
  asks with `GET /me` whether that is the visitor.
- `teardown` deletes the accounts after the run, even if you stop it or `--timeout` is over.
  That may take up to ten minutes, and ends early if nothing can be deleted for 30 seconds. The
  answer says how many are left and names three of them. To find the others, look for `run-`:
  every `{{.visitor}}` begins like that. A second Ctrl-C leaves them all.
- Without `teardown` you have to say `--keep-accounts`.

### Other ways

| `strategy` | Where the login comes from |
|---|---|
| `pool` | Tokens you already have, in `users` or `source` (`csv`, `jsonl` or `tokens`, one per line). The value of a session cookie goes into every step that needs the login, like this: `headers: { Cookie: "sid={{.token}}" }`. |
| `login` | Every visitor logs in, see above. |
| `bootstrap-signup` | Every visitor signs up, see above. |
| `mint` | tmula signs a JWT itself, if you have the key: `mint: { alg: HS256, secretEncoding: raw, key: { env: JWT_KEY }, subject: "user-{{.userIndex}}", ttl: 1h }`. Also `RS256` and `ES256`. |
| `exec` | A command prints the token: `exec: { command: [vault, token, create, -field=token] }`. It only runs with `--allow-exec`. |

A login page of Google, Auth0 or the like cannot be automated. Log in yourself and take the
token or the cookie from the browser.

If a token from `login` expires during the run, tmula fetches a new one: with the refresh
token, if the login gave it one, and with a new login otherwise. For a login that is not a form,
`login: { refresh: { request: POST /token, body: … } }` says how, with `{{.refreshToken}}`. The
tokens of the other strategies have to last until the run is over.

## In a pipeline

```bash
tmula run journey.yaml --target http://localhost:3000 --peak 100 --fail-on-findings --yes
```

Set `--peak` to what the server has to hold. The default looks for the point where it breaks,
and there always is one. `--yes` answers the question about the target, because nobody is
there to do it.

| Exit code | Meaning |
|---|---|
| 0 | no reason to fail; without one of the flags below, not even a step that breaks is one |
| 1 | no answer: the server was down, a step let nobody through, the run was cut short |
| 2 | something breaks or keeps failing (with `--fail-on-findings`) |
| 3 | something is new, or [clearly worse](#only-what-is-new) than before (with `--baseline-file` or `--baseline`) |

### GitHub Actions

```yaml
name: load
on: pull_request
jobs:
  load:
    runs-on: ubuntu-latest
    permissions: { contents: read, pull-requests: write }
    steps:
      - uses: actions/checkout@v4
      - run: docker compose up -d --wait      # your server
      - uses: chordpli/tmula@v0.1.0
        with:
          scenario: journey.yaml
          target: http://localhost:3000
          peak: 100
          pr-comment: true
```

The answer is on the page of the workflow and, with `pr-comment`, in the pull request. The job
installs the latest release of tmula; `version` pins it to one, like `v0.1.0`.
[action.yml](../action.yml) lists all inputs.

`fail-on` says what fails the job: `findings`, any step that breaks or keeps failing; `new`,
only what is new or clearly worse than in `baseline-file`; `none`, nothing that is found. By
default it is `new` with a `baseline-file` and `findings` without one. A run that could not
test anything fails the job in any case.

Other flags go into `extra-args`, quoted as in a terminal. If visitors need a token, set
`TOKEN: ${{ secrets.TOKEN }}` under `env` of the job and `extra-args: --auth-source env:TOKEN`.

### Only what is new

If the server has problems you know of, compare with an earlier result instead:

```bash
tmula run journey.yaml --json --yes > main.json            # on the main branch
tmula run journey.yaml --baseline-file main.json --yes     # on a change
```

The second command ends with 3 if something fails that did not fail before, breaks at less
than half the load, or fails at least twice as often under the same load. Smaller differences
are normal between two runs of the same server. What only one of the two runs could see,
because it pushed harder, is listed but does not count. On one machine `--baseline run-…`
compares with a result tmula has kept.

What you have accepted for now goes into a file for `--known-issues`, with the last day (UTC)
on which it may pass:

```yaml
- category: fails
  where: get_items_id
  reason: "item 113 has no price, fixed with the next import"
  expires: 2027-01-31
```

`category` and `where` are in the JSON report under `findings`; the summary of a failed job
has the entry ready to copy. If a step that is known to fail now and then breaks under the
load, the job fails all the same.

## The console on a server

```bash
tmula serve --addr :8080
docker run --rm -p 127.0.0.1:8080:8080 tmula     # after: docker build -t tmula .
```

`tmula` and `tmula serve` only listen on your own machine. With `--addr :8080` everybody in
your network can open the console. There is no login, and whoever opens it can start runs
from that machine, so put it behind a proxy with a login. If it is opened under a host name,
tell tmula which: `--allow-host tmula.example.com`.

**Sharing a result.** "Save as a file" writes one HTML file that needs nothing else. "Copy as
image" is for a chat. A console that others can reach also has "Copy the link"; it shows the
result and nothing more, and works until tmula is restarted.

**Where results are.** The latest 200 are in `~/Library/Application Support/tmula/runs` on
macOS and in `~/.config/tmula/runs` on Linux, those of the command line too. A console started
with `--store FILE` keeps its own elsewhere, one with `--store none` nowhere.

## Other kinds of load

Without `probe`, a scenario file sends a load that you set yourself. Nobody walks alone
before or after it. So you hear which step fails and at which load, but not whether the load
or a bug is to blame.

```bash
tmula run journey.yaml --users 50                        # 50 visitors at once, one visit each
tmula run journey.yaml --open 20 --ramp-to 200 --for 5m  # new visitors per second, from 20 to 200
```

`--users` ignores the `probe` of a file. `--open` does not: if there is one, as in every file
from `init`, lone visitors still walk before and after your load. Take `probe` out of the file
if you don't want that. A file with none of `probe`, `users` and `open` sends 20 visitors at
once.

In the file these are `users: 50` and `open: { from: 20, to: 200, forSeconds: 300 }`.
`open` also takes `rampSeconds` and `holdSeconds`, if the climb should not take the whole
time, and `thinkMs: [200, 800]` for the pause between two steps. `segments` splits the
visitors into groups with a start and a pace of their own, and `deviationRate: 0.1` lets one
in ten wander off at every step. One machine has up to 10,000 visitors on their way and sends
up to 10,000 requests per second.

`limits: { errorRate: 0.05, p95LatencyMs: 800 }` adds limits of your own for the whole run.
`metrics: { prometheus: http://localhost:9090, queries: [{ name: connections, query: pg_stat_activity_count }] }`
reads series from your Prometheus over the time of the run. They are in the JSON report and in
the summary of a pipeline, not in the terminal or the console. `allow` has to name its host and
that of the target.

### Several machines

```bash
tmula serve --role worker --addr :9101           # on each of them
tmula serve --role master --addr :8080 --workers 10.0.0.5:9101,10.0.0.6:9101
tmula run journey.yaml --users 5000 --engine http://10.0.0.4:8080
```

Only a fixed number of visitors (`--users`) can be spread like this. The comparison of a lone
visitor with a crowd, and `--open`, take place on one machine. One is enough for thousands of
requests per second; `tmula bench --target http://localhost:3000 --get /health` spends five
seconds measuring how much yours can send.

Passwords and tokens are never sent to another machine. For a journey that signs in, write
`source: { env: TOKEN }` or `mint` and set the variable on every worker. If a worker is lost
during the run, there is no result. Workers have no login and no encryption, so keep them in a
private network.

## The HTTP API

The console uses it, and so can you. All paths are below `/api`.

| | |
|---|---|
| `POST /import` | a log, OpenAPI document or HAR as the body; returns the journey |
| `POST /experiments` | the `graph`, `templates`, `start`, `maxSteps` and `skip` from `/import`, plus `targetEnv: { baseUrl: … }` and `probe`; returns an `id`. Without `skip`, steps that delete something are sent, too |
| `POST /experiments/{id}/run` | starts it; returns a `runId` |
| `GET /runs` | the latest runs |
| `GET /runs/{id}/stream` | what is happening, as server-sent events |
| `POST /runs/{id}/kill` | stops it |
| `GET /runs/{id}/report` | the result, with `going` as long as the run is not over; `/report.html` is the same as a page that opens in any browser |

`GET /healthz`, without `/api`, says whether tmula is up. `tmula run --json` prints the same
report.

## Safety and privacy

- **Only the target.** A run talks to the host of `target` and those in `allow`. It does not
  follow a redirect to another one.
- **A question first.** If the target is neither your machine nor in a private network, tmula
  asks before it sends any load. In a pipeline `--yes` answers that. A coding agent can't
  answer it for you: write the host into a file `.tmula-allow` where the command runs.
- **A limit.** In any one second a run sends at most 1.5 times its peak, or 10 requests if that
  is more, redirects included. It never has more than 2,000 visits open at once. `--users` and
  `--open` have [limits of their own](#other-kinds-of-load).
- **It stops at once.** Ctrl-C and "Stop" end every request. Only the accounts that a run has
  made are still deleted. If the server is down, the run stops by itself.
- **Marked requests.** Every request of a visitor carries `X-Tmula-Run-ID` and
  `X-Tmula-Session-ID`, so you can tell them apart in your server log and clean up afterwards.
- **No secrets kept.** Passwords, tokens and cookies stay in memory. Kept and shared results
  don't have them. To run an old result again after tmula was restarted, fill them in again.
- **Closed to other web sites.** Pages in your browser cannot start runs in the console behind
  your back.
- **No telemetry.** tmula talks to your target and to nobody else.

## When something is in the way

**"POST /login doesn't work even for one visitor".** Read what the server said below it. A 400
or 422 mostly means that the body is missing, a 401 that the login is: see
[Fill in what a log does not have](#2-fill-in-what-a-log-does-not-have). To test the rest
without this step, use `--skip`. A step that fails often, but not always, can have bad luck
three times in a row: then run it again.

**A 403 on every POST.** The site probably protects its forms with a CSRF token. If a JSON
answer before it has the token, take it from there with `extract` in a scenario file.
Otherwise turn the protection off on the test server.

**"Too many requests" (429).** You have met the rate limit of the server, not its capacity.
Raise it for the test.

**The certificate is not trusted.** Add `--insecure`, or tick the box in the console.

**"It held", but it should not have.** Push harder with `--peak`. If tmula says that the load
could not climb any further, the server answered so slowly that 2,000 visits were open at once.
Pushing harder changes nothing then.

**"Not settled".** The failure is too rare to settle in the time the run had. The console has a
button to look longer; in a scenario file raise `replaySeconds`.

**From inside a container** `localhost` is the container itself. A server on your computer is
`http://host.docker.internal:3000`; on Linux `docker run` needs
`--add-host=host.docker.internal:host-gateway` for that.

**The wrong language.** `--lang en` or `--lang ko`; the console has a switch at the top.

## Examples

`tmula demo` is the quickest look. To try the same shop by hand, start it in a terminal of
its own, in a copy of this repository:

```bash
make shop      # http://localhost:9000
```

| You have | Write |
|---|---|
| an access log | `tmula run examples/imports/shop-access.log --target http://localhost:9000` |
| an OpenAPI document | `tmula run examples/imports/shop.openapi.yaml` |
| a recording from the browser (HAR) | `tmula run examples/imports/shop-session.har` |
| a scenario | `tmula run examples/shop/scenario.yaml` |
| one address | `tmula run --get /browse --target http://localhost:9000` |

Three things are wrong with the shop:

| Step | The fault | What tmula says |
|---|---|---|
| `POST /checkout` | There are two database connections, and every order keeps one for 0.7 seconds. The next order waits, and gives up with a 503 after a second. | It breaks first, and it is the load. |
| `POST /cart` | One of the twelve servers behind it is broken. | A bug: it fails about 1 in 12 times, even alone. |
| `GET /product/1042` | It always answers 500. | It fails only for `/product/1042`. Only the access log asks for it, so the other examples don't find this one. |

`make ticketing` starts a second server, a box office for concerts, for
`examples/ticketing/scenario.yaml`. It copes with the crowd, but three steps fail now and then,
even alone: holding a seat about 1 in 5 times, paying 1 in 10, opening a show 1 in 33.

## What is where

One Go binary with the console inside. `make help` lists the commands.

| Path | |
|---|---|
| `server/cmd/tmula` | the command line |
| `server/internal/importer` | learns the journey from a log, OpenAPI or HAR |
| `server/internal/fill` | puts copied requests into the steps |
| `server/internal/runspec`, `scenariofile` | what a run is, and the file format |
| `server/internal/workload`, `load`, `engine` | arrivals, visitors and their requests |
| `server/internal/verdict` | decides what broke first and why; pure functions, tested by simulation |
| `server/internal/api` | runs, live view, results, the HTTP API |
| `server/internal/auth` | the ways to sign in |
| `server/internal/safety`, `mask` | the limits, and what counts as a secret |
| `server/internal/gate` | the comparison with an earlier run |
| `server/internal/cluster` | several machines |
| `server/internal/demo` | the shop of `tmula demo` and its log |
| `web/` | the console; `make web` writes it to `server/internal/web/static`, which is committed |
| `.claude/` | for Claude Code: the skill `/tmula`, and a hook that keeps it from sending load to a server outside your network |

Tests: `make test` for the server, `npm test` in `web/`.
