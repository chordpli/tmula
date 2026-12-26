#!/usr/bin/env python3
# The part of tmula-guard that decides. tmula-guard.sh hands it the JSON of a
# PreToolUse(Bash) hook on stdin and the project directory as the argument.
#
# Exit code 2 blocks the command and shows the message to the agent, 0 lets it pass.
import gzip
import ipaddress
import json
import os
import re
import shlex
import sys
from urllib.parse import urlparse

SENDS = {"run", "bench"}
SENDS_NOTHING = {"init", "serve", "demo", "version", "help"}
HELP = {"-h", "-help", "--help", "-help-all", "--help-all"}
SHELLS = {"bash", "sh", "zsh", "eval", "ssh"}
PIPED = "-"  # how tmula is told to read a file from a pipe
# Files that say nothing about where a run goes.
OTHER_FILES = {"--curl", "--known-issues", "--baseline-file", "--summary", "--auth-source"}


def block(message):
    sys.stderr.write("tmula-guard: " + message + "\n")
    sys.exit(2)


def calls(text, cwd):
    """The words that follow each tmula in a shell command, up to the end of its part, and
    the folder it runs in."""
    text = text.replace("\\\n", " ").replace("\n", " ; ").replace("`", " ")
    try:
        lexer = shlex.shlex(text, posix=True, punctuation_chars=True)
        lexer.whitespace_split, lexer.commenters = True, ""
        words = list(lexer)
    except ValueError:  # a quote without an end
        words = re.findall(r"[;&|()<>]+|[^\s;&|()<>'\"]+", text)
    names = {"tmula"}
    found, now, part, redirected, outer = [], None, [], False, []
    for word in words:
        given = re.fullmatch(r"(\w+)=(\S*)", word)
        name = given[2] if given else word
        name = os.path.basename(re.sub(r"[@:][^/@:]*$", "", name.rstrip("/")))
        if re.fullmatch(r"[;&|()<>]+", word):
            # What stands in $(...) or <(...) is a command of its own, and the one around
            # it goes on behind it.
            for sign in word:
                if sign == "(":
                    outer.append((now, part, cwd))
                    now, part = None, []
                elif sign == ")":
                    inner = now
                    now, part, cwd = outer.pop() if outer else (None, [], cwd)
                    if now is None and inner == []:
                        now = inner  # $(which tmula) run ...
                elif sign in ";&|" and not re.search("[<>]", word):
                    now, part = None, []
            redirected = word[-1] in "<>&" and re.search("[<>]", word) is not None
        elif redirected:
            redirected = False  # the name of the file that gets the output
        elif given and name in names:  # T=./bin/tmula; $T run ...
            names |= {given[1], "$" + given[1], "${" + given[1] + "}"}
        elif name in names:
            now = [PIPED] if "xargs" in part else []
            found.append((cwd, now))
        elif now is not None:
            now.append(word)
        else:
            if part == ["cd"]:
                cwd = os.path.join(cwd, os.path.expanduser(word))
            if "tmula" in word and re.search(r"\s", word):
                # bash -c "tmula run ..." and "$(tmula run ...)" are calls, but a commit
                # message is not. So only an address outside counts in there.
                runs = SHELLS & {os.path.basename(w) for w in part} or re.search(r"\$\(\s*\S*tmula\s", word)
                found += [(d, w if runs else ["--quoted"] + w) for d, w in calls(word, cwd)]
                if found and found[-1][1] == ["--quoted"]:
                    now = found[-1][1]  # "$(which tmula)" run ...
            part.append(word)
    return found


def as_json(text):
    try:
        return json.loads(text)
    except ValueError:
        return None


def addresses(path):
    """Where a file says its requests go: the target of a scenario, the servers of an
    OpenAPI document or the site of a HAR recording. An access log says nothing."""
    with open(path, "rb") as f:
        data = f.read()
    if data.startswith(b"\x1f\x8b"):
        data = gzip.decompress(data)
    text = data.decode("utf-8-sig", "replace")
    doc = as_json(text)
    if isinstance(doc, dict):
        doc = {key.lower(): v for key, v in doc.items()}
        if isinstance(doc.get("log"), dict):  # HAR: the first request names the site
            entries = doc["log"].get("entries") or [{}]
            return [(entries[0].get("request") or {}).get("url") or ""]
        servers = [s.get("url") for s in doc.get("servers") or [] if isinstance(s, dict)]
        return [a for a in [doc.get("target"), doc.get("host")] + servers if isinstance(a, str)]
    if as_json(text.lstrip().partition("\n")[0]):
        return []  # a log with one JSON object per line
    # YAML. Python can't read it without a package that few computers have, so its lines
    # have to do. The address stands at the start of one; only in a file of another shape,
    # like {flow: [...], target: ...}, it can be anywhere.
    quoted = r"""(?<!\w)("(?:\\[\s\S]|[^"\\])*"|'[^']*')"""
    text = re.sub("(?m)" + quoted + r"|(?:^|(?<=\s))#.*", lambda m: m[1] or "", text)  # no comments
    value = r"[\"']?\s*:\s*[\"']?([^\"'\s,}]+)"
    for before in (r"(?im)^[\"']?", r"(?i)[\s{,][\"']?"):
        servers = re.findall(before + r"servers[\"']?\s*:(.*\n?(?:[ \t-].*\n?|\r?\n)*)", text)
        found = re.findall(before + "(?:target|host)" + value, text) + re.findall(r"\burl" + value, "".join(servers))
        if found:
            return found
    return []


def host_of(address):
    """The host of an address the way tmula reads it, or None if it can't be told."""
    if "://" not in address:
        address = "http://" + address
    try:
        host = (urlparse(address).hostname or "").lower()
    except ValueError:
        return None
    return host if re.fullmatch(r"[a-z0-9._:%-]+", host) else None


def ours(host):
    """This machine or its own network."""
    if host == "localhost" or host.endswith((".localhost", ".local")):
        return True
    try:
        ip = ipaddress.ip_address(host.split("%")[0])
        return ip.is_loopback or ip.is_private or ip.is_link_local or ip.is_unspecified
    except ValueError:
        return False


def allowed(dirs):
    """The hosts the user has opened."""
    hosts = os.environ.get("TMULA_ALLOW_TARGET", "")
    for d in dirs:
        try:
            with open(os.path.join(d, ".tmula-allow")) as f:
                hosts += " " + " ".join(line for line in f if not line.lstrip().startswith("#"))
        except OSError:
            pass
    return {h.lower() for h in re.split(r"[,\s]+", hosts) if h}


def check(words, cwd, open_hosts):
    quoted = words[:1] == ["--quoted"]
    words = words[quoted:]
    if HELP & set(words) or [w for w in words if w != PIPED][:1] and words[0] in SENDS_NOTHING:
        return
    targets, names, flags, before = [], [], set(), ""
    for word in words + [""]:
        flag, _, value = re.sub(r"^--?(?=\w)", "--", word).partition("=")
        if flag == "--target" and value:
            targets.append(value)
        elif before == "--target":
            targets.append(word)
        elif word and (word == PIPED or not word.startswith("-")) and before not in OTHER_FILES:
            names.append(word)
        flags.add(flag)
        before = "" if value else flag
    # tmula <file> only looks, unless it is told where to go or to print a result.
    if not (SENDS & set(words) or targets or "--json" in flags):
        return
    names = [n for n in names if n not in SENDS]
    if not targets:
        files = [os.path.join(cwd, os.path.expanduser(n)) for n in names]
        files = [f for f in files if os.path.isfile(f)]
        for f in files:
            targets += [a for a in addresses(f) if not a.startswith("/")]
        if not files and names and not quoted:
            why = "its file comes from a pipe" if names[0] == PIPED else f"there is no file {names[0]!r}"
            block(f"can't tell where this run goes: {why}.\n"
                  "  Write its path out, without variables, or add --target.")
    for target in targets:
        host = host_of(target)
        if host is None and not quoted:
            block(f"can't tell where this run goes: {target!r} is no address.\n"
                  "  Write it out, without variables, like --target http://localhost:3000.")
        if host is None or ours(host) or {host, "all", "*"} & open_hosts:
            continue
        block(f"no load for '{host}': it is neither this machine nor in a private network, so real\n"
              "  people may be using it. If the user confirms that it is a test server they may load,\n"
              "  they can open it by adding the host to a .tmula-allow file in the project, or with\n"
              f"  TMULA_ALLOW_TARGET=\"{host}\" in the environment Claude Code starts in.")


def main():
    project = sys.argv[1] if len(sys.argv) > 1 else os.getcwd()
    try:
        data = json.load(sys.stdin)
    except ValueError:
        return
    command = (data.get("tool_input") or {}).get("command") or ""
    cwd = data.get("cwd") or project
    for folder, words in calls(command, cwd):
        check(words, folder, allowed((cwd, project)))


try:
    main()
except Exception as err:  # what can't be read can't be let through either
    block(f"can't tell where this run goes: {err}")
