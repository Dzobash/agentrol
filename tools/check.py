#!/usr/bin/env python3
"""Checks links, private data, and logo files. Uses only the standard library.

Modes:
  no arguments       the files in the working tree ("make check", and last in the pre-push hook)
  --staged           the content staged in the Git index (pre-commit hook)
  --pre-push         every outgoing commit, refs read from stdin (pre-push hook)
  --commit-msg FILE  a commit message (commit-msg hook)

Every mode also uses the optional list of personal patterns, and --pre-push also runs
Betterleaks (ADR 0015).
"""

import getpass
import ipaddress
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tomllib
import unicodedata
import warnings
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parent.parent
SAFE_USERS = {"you", "user", "runner", "root"}
# Accounts that systems create by default. As ordinary words they say nothing about a person.
DEFAULT_NAMES = SAFE_USERS | {"admin", "administrator", "build", "builder", "debian", "docker", "fedora", "linux", "ubuntu", "vagrant"}
SAFE_HOME_USERS = SAFE_USERS | {"public", "default"}
FWD = r"(?:\\/|/|%2[fF])"
WIN_SEP = r"(?:\\/|\\\\|\\|/|%2[fF]|%5[cC])"
HOME_PATH = re.compile(
    rf"(?:{FWD}(?:home|Users){FWD}|(?i:(?:[A-Za-z]:|{FWD}mnt{FWD}[A-Za-z]){WIN_SEP}users{WIN_SEP}))([\w.-]+)"
)
SAFE_EMAIL = re.compile(
    r"^(noreply@.+|git@(github\.com|gitlab\.com|codeberg\.org)|.+@(.+\.)?(example\.(com|org|net)|users\.noreply\.github\.com))$"
)
# "-" also stands inside a part, so only "_" may start another one. Two ways to read the same text get extremely slow.
IMAGE_SCALE = re.compile(r"@\dx(?:-[A-Za-z0-9-]+)?(?:_[A-Za-z0-9-]+)*\.(?:png|jpe?g|gif|webp|svg|avif|ico|bmp|tiff?)$", re.I)
DOC_NETS = [ipaddress.ip_network(n) for n in ("0.0.0.0/32", "192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "127.0.0.0/8")]
DOC6_NET = ipaddress.ip_network("2001:db8::/32")
SAFE6 = (ipaddress.IPv6Address("::"), ipaddress.IPv6Address("::1"))
# Assigned prefixes where even a two-group address (link-local, ULA, global, multicast) is real.
REAL_SHORT6 = [ipaddress.ip_network(n) for n in ("2000::/3", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8")]
DOTTED_NUMBERS = re.compile(r"\d+(?:\.\d+)+")
IPV6_TOKEN = re.compile(r"(?<![0-9A-Za-z])[0-9A-Fa-f:]+(?![0-9A-Za-z])")
DEVICE_ID = re.compile(r"(?<![0-9A-Fa-f])[0-9A-Fa-f]{4}:[0-9A-Fa-f]{4}(?![0-9A-Fa-f])")
PNG_CHUNKS = {b"IHDR", b"PLTE", b"tRNS", b"IDAT", b"IEND", b"pHYs", b"sRGB", b"gAMA"}
KEYS = re.compile(
    r"-----BEGIN [A-Z ]*PRIVATE KEY"
    r"|(?<![A-Za-z0-9])(?:gh[pousr]_|github_pat_|sk-|xox[bp]-)[A-Za-z0-9_-]{16,}"
    r"|(?<![A-Za-z0-9])AKIA[A-Z0-9]{16}(?![A-Za-z0-9])"
)
RULES_LIMIT = 24000
SUBJECT = re.compile(r"^(feat|fix|docs|test|refactor|ci|chore|build|perf|revert)(\([^)]+\))?!?: .+")
GIT_SUBJECT = re.compile(r"^(?:Merge|Revert|fixup!|squash!) ")
OBJECT_ID = re.compile(r"[0-9a-f]{40}|[0-9a-f]{64}")
PIN = ROOT / "tools" / "betterleaks.json"
# The same flags as in CI. Never add -v, --validate or --analyze: they send found keys to their provider.
SCAN_FLAGS = ("--include=merges,commit-messages,tag-messages", "--redact", "--silent", "--no-allow-signatures")


class Refused(Exception):
    """A check that cannot run. The message is safe to print."""


class PersonalPatterns:
    """The owner's own private words. Neither a pattern nor a match may ever be printed (ADR 0015).

    The list is a Betterleaks configuration with [[rules]], shared with other projects, or plain lines.
    """

    # A line that only TOML has. A file with one is never read as plain lines, so a mistake cannot hide in it.
    TOML = re.compile(r"""\[|[\w."'-]+\s*=""")
    # Python reads these letter groups of Go as something else, without an error.
    GO_ONLY = re.compile(r"\[:\^?\w+:\]")

    def __init__(self, text: str = ""):
        self.words, self.regexes = [], []
        lines = [line.strip() for line in text.split("\n")]
        lines = [line for line in lines if line and not line.startswith("#")]
        if any(self.TOML.match(line) for line in lines):
            self.add_rules(text)
            return
        for line in lines:
            if line.startswith("re:"):
                self.add_regex(line[3:].strip(), re.I | re.M, "a line that starts with re:")
            else:
                self.words.append(self.fold(line))

    def add_rules(self, text: str) -> None:
        try:
            rules = tomllib.loads(text).get("rules")
        except tomllib.TOMLDecodeError:
            raise Refused("personal patterns: the list is not valid TOML") from None
        if not isinstance(rules, list) or not rules:
            raise Refused("personal patterns: the list is TOML, but it has no [[rules]]")
        for rule in rules:
            # Only the regex counts. What else would narrow a rule, such as a path, is left out on purpose.
            self.add_regex(rule.get("regex") if isinstance(rule, dict) else None, 0, "the regex of a rule")

    def add_regex(self, source: object, flags: int, what: str) -> None:
        regex = None
        if isinstance(source, str) and not self.GO_ONLY.search(source):
            try:
                with warnings.catch_warnings():
                    warnings.simplefilter("error")  # Python warns about a set that may mean something else
                    regex = re.compile(unicodedata.normalize("NFC", source), flags)
            except (re.error, OverflowError, RecursionError, Warning):
                pass
        if regex is None or regex.search(""):  # one that matches an empty text would match every file
            raise Refused(f"personal patterns: {what} is missing or is not a usable regular expression")
        self.regexes.append(regex)

    @staticmethod
    def fold(text: str) -> str:
        """Upper and lower case, and the two ways to store a letter with an accent, count as equal."""
        return unicodedata.normalize("NFC", unicodedata.normalize("NFD", text).casefold())

    def __bool__(self) -> bool:
        return bool(self.words or self.regexes)

    def found_in(self, text: str) -> bool:
        if self.words:
            folded = self.fold(text)
            if any(word in folded for word in self.words):
                return True
        if self.regexes:
            text = unicodedata.normalize("NFC", text)
        return any(regex.search(text) for regex in self.regexes)


PERSONAL = PersonalPatterns()  # main() fills it, so importing this file never opens the list


def load_personal_patterns() -> PersonalPatterns:
    """Read the optional list outside the repository. Only a missing or empty list is a warning.

    The first variable and the default place are the same as in the owner's other projects (ADR 0015).
    """
    named = os.environ.get("PROJECT_PRIVACY_FILE") or os.environ.get("AGENTROL_PERSONAL_PATTERNS")
    config = os.environ.get("XDG_CONFIG_HOME", "")
    folder = Path(config) if os.path.isabs(config) else Path.home() / ".config"
    path = Path(named) if named else folder / "repository-privacy" / "personal-patterns.txt"
    try:
        if path.resolve().is_relative_to(ROOT):
            raise Refused("personal patterns: the list must stay outside the repository")
        patterns = PersonalPatterns(path.read_text(encoding="utf-8-sig"))
    except FileNotFoundError:
        if path.is_symlink():
            raise Refused("personal patterns: the list could not be read") from None
        patterns = PersonalPatterns()
    except (OSError, RuntimeError, ValueError):
        raise Refused("personal patterns: the list could not be read") from None
    if not patterns:
        if os.environ.get("AGENTROL_REQUIRE_PERSONAL_PATTERNS", "0") not in ("", "0"):
            raise Refused("personal patterns: the list is required, but it is missing or empty")
        print("warning: no list of personal patterns, so they are not checked (see CONTRIBUTING.md)", file=sys.stderr)
    return patterns


def git(*args: str, text: bool = True, input_data: bytes | str | None = None):
    if isinstance(input_data, str):
        input_data = input_data.encode()
    # A push sends the real objects, so never read what "git replace" or a graft shows instead of them.
    env = os.environ | {"GIT_NO_REPLACE_OBJECTS": "1", "GIT_GRAFT_FILE": os.devnull}
    run = subprocess.run(["git", *args], cwd=ROOT, env=env, input=input_data, capture_output=True, check=True)
    return run.stdout.decode("utf-8", "replace") if text else run.stdout


def read_blobs(shas: list[str]) -> dict[str, bytes]:
    """Read multiple Git blobs in a single cat-file --batch call."""
    unique = list(dict.fromkeys(shas))
    if not unique:
        return {}
    raw = git("cat-file", "--batch", text=False, input_data="\n".join(unique) + "\n")
    blobs, pos = {}, 0
    for sha in unique:
        end = raw.index(b"\n", pos)
        header = raw[pos:end].decode("ascii", "replace").split()
        pos = end + 1
        if len(header) < 3 or header[1] != "blob":
            raise ValueError(f"missing blob {sha[:10]}")
        size = int(header[2])
        blobs[sha] = raw[pos:pos + size]
        pos += size + 1
    return blobs


def parse_ipv6(value: str) -> tuple[ipaddress.IPv6Address, int] | None:
    token = value
    if token.startswith(":") and not token.startswith("::"):
        token = token[1:]
    candidates = (token, token[:-1]) if token.endswith(":") else (token,)
    for candidate in candidates:
        if candidate.count(":") < 2:
            continue
        try:
            address = ipaddress.IPv6Address(candidate)
        except ValueError:
            continue
        groups = sum(1 for group in candidate.split(":") if group)
        return address, groups
    return None


def check_private(text: str) -> list[str]:
    """Return the kinds of private data found. Never include the values themselves."""
    errors = []
    for user in HOME_PATH.findall(text):
        if user.lower() not in SAFE_HOME_USERS:
            errors.append("home folder of a real user")
    for mail in re.findall(r"[\w.+-]+@[\w-]+(?:\.[\w-]+)+", text):
        if not (SAFE_EMAIL.match(mail) or IMAGE_SCALE.search(mail)):
            errors.append("email address")
    for match in DOTTED_NUMBERS.finditer(text):
        start = match.start()
        before = text[start - 1] if start > 0 else ""
        before_prev = text[start - 2] if start > 1 else ""
        # Skip version strings written as v1.2.3.4 (or v1.2.3.4.5).
        if before in ("v", "V") and not before_prev.isalnum():
            continue
        parts = match.group().split(".")
        # Digits glued to a word (e.g. "node1.<ip>") belong to that word, not the run.
        if before.isalpha() and len(parts) > 4:
            parts = parts[1:]
        if len(parts) == 5:
            end = match.end()
            trace = text[max(0, start - 3):start] in (" > ", " < ") or text[end:end + 3] in (" > ", " < ")
            port_part = parts[4].lstrip("0") or "0"
            port_like = len(port_part) > 3 or int(port_part) > 255
            if port_like or trace:
                parts = parts[:4]
        if len(parts) != 4:
            continue
        try:
            address = ipaddress.IPv4Address(".".join(parts))
        except ValueError:
            continue
        if not any(address in net for net in DOC_NETS):
            errors.append("IP address")
    for value in IPV6_TOKEN.findall(text):
        parsed = parse_ipv6(value)
        if not parsed:
            continue
        address, groups = parsed
        if address in DOC6_NET or address in SAFE6:
            continue
        # Three or more groups, or two groups in an assigned IPv6 prefix:
        # catches short real link-local/ULA/global addresses while ignoring a::b and 12::30.
        if groups >= 3 or (groups == 2 and any(address in net for net in REAL_SHORT6)):
            errors.append("IPv6 address")
    if KEYS.search(text):
        errors.append("key or token")
    # The names of this computer and its user, without storing them anywhere.
    for name, what in ((getpass.getuser(), "your user name"), (socket.gethostname(), "this computer's name")):
        if len(name) > 3 and name.lower() not in DEFAULT_NAMES and re.search(rf"(?<![A-Za-z0-9]){re.escape(name)}(?![A-Za-z0-9])", text, re.I):
            errors.append(what)
    if PERSONAL.found_in(text):
        errors.append("personal pattern found")
    return errors


def anchors(text: str) -> set[str]:
    found: set[str] = set()
    for title in re.findall(r"^#{1,6} +(.+?) *$", re.sub(r"^ *(```|~~~).*?^ *\1", "", text, flags=re.M | re.S), re.M):
        title = re.sub(r"\[([^]]*)\]\([^)]*\)", r"\1", title).lower()
        slug = re.sub(r"[^\w\- ]", "", title).replace(" ", "-")
        n, unique = 0, slug
        while unique in found:
            n += 1
            unique = f"{slug}-{n}"
        found.add(unique)
    return found


def has_outside_symlink(path: Path) -> bool:
    """Return True if path or any parent inside ROOT is a symlink leading outside ROOT."""
    cur = ROOT
    for part in path.relative_to(ROOT).parts:
        cur = cur / part
        if cur.is_symlink():
            try:
                link = Path(os.readlink(cur))
                target = link if link.is_absolute() else cur.parent / link
                resolved = target.resolve()
            except (OSError, RuntimeError):
                return True
            if not resolved.is_relative_to(ROOT):
                return True
            cur = resolved
        elif not cur.exists():
            break
    return False


def link_target(start: Path, target: str) -> tuple[Path | None, str | None]:
    """Resolve a Markdown link target without crossing a symlink outside ROOT."""
    if os.path.isabs(target):
        return None, "broken link"
    try:
        cur = start.resolve()
    except (OSError, RuntimeError):
        return None, "broken link"
    for part in PurePosixPath(target).parts:
        if part in ("", "."):
            continue
        if part == "..":
            cur = cur.parent
            if not cur.is_relative_to(ROOT):
                return None, "broken link"
            continue
        cur = cur / part
        if cur.is_symlink():
            try:
                link = Path(os.readlink(cur))
                resolved = (link if link.is_absolute() else cur.parent / link).resolve()
            except (OSError, RuntimeError):
                return None, "symlink outside the repository"
            if not resolved.is_relative_to(ROOT):
                return None, "symlink outside the repository"
            cur = resolved
    try:
        final = cur.resolve()
    except (OSError, RuntimeError):
        return None, "broken link"
    if not final.is_relative_to(ROOT):
        return None, "broken link"
    return final, None


def check_links(path: Path, text: str) -> list[str]:
    errors = []
    body = re.sub(r"^ *(```|~~~).*?^ *\1", "", text, flags=re.M | re.S)
    links = re.findall(r"\]\(([^)\s]+)\)", body) + re.findall(r'(?:src|srcset|href)="([^"]+)"', body)
    for link in links:
        if re.match(r"[a-z]+:", link):
            continue
        target, _, anchor = link.partition("#")
        if target:
            dest, err = link_target(path.parent, target)
            if err:
                errors.append(err)
                continue
        else:
            dest = path
        if not dest.exists():
            errors.append("broken link")
        elif anchor and dest.is_file() and dest.suffix == ".md":
            try:
                dest_text = dest.read_text(errors="replace")
            except OSError:
                errors.append("linked file could not be read")
            else:
                if anchor not in anchors(dest_text):
                    errors.append("missing heading")
    return errors


def check_svg(text: str) -> list[str]:
    bad = re.findall(r"<(?:script|text|image|metadata|style)\b|inkscape:|sodipodi:|\bon\w+=|(?:href|url)\s*[=(]\s*[\"']?(?:https?:|data:)", text)
    return [f"not allowed in a logo file: {'private data' if check_private(b) else b}" for b in bad]


def check_png(data: bytes) -> list[str]:
    if data[:8] != b"\x89PNG\r\n\x1a\n":
        return ["not a PNG file"]
    pos, errors = 8, []
    while pos < len(data):
        if pos + 12 > len(data):
            return ["not a PNG file"]
        kind = data[pos + 4:pos + 8]
        if kind not in PNG_CHUNKS:
            errors.append("metadata in image")
        pos += 12 + int.from_bytes(data[pos:pos + 4], "big")
    return errors


def safe_label(name: str) -> str:
    """Return name if it holds no private data; otherwise name its safe folder."""
    if not check_private(name):
        return name
    parts = PurePosixPath(name).parts
    safe_parent = []
    for part in parts[:-1]:
        if check_private(part) or check_private("/".join((*safe_parent, part))):
            break
        safe_parent.append(part)
    folder = "/".join(safe_parent) or "."
    return f"{folder}/<file name with private data>"


def check_link_text(link: str, base: Path) -> list[str]:
    """Check the stored text of a symlink. The target itself is never opened."""
    errors = check_private(link)
    target = Path(link) if os.path.isabs(link) else base / link
    try:
        outside = not target.resolve().is_relative_to(ROOT)
    except (OSError, RuntimeError):
        outside = True
    if outside:
        errors.append("symlink outside the repository")
    return errors


def check_stored(name: str, mode: str, data: bytes) -> list[str]:
    """Check one file stored in Git: its repository-relative name and its content."""
    errors = check_private(name)
    if mode == "120000":
        errors += check_link_text(data.decode("utf-8", "replace"), (ROOT / name).parent)
    elif mode == "160000":
        pass  # a submodule reference
    elif name.lower().endswith(".png"):
        errors += check_png(data)
    else:
        try:
            text = data.decode()
        except UnicodeDecodeError:
            errors.append("unexpected binary file")
        else:
            errors += check_private(text)
            if name.endswith(".svg"):
                errors += check_svg(text)
    return errors


def check_copyable(name: str, text: str) -> list[str]:
    """Find what stops a shared file from working as a copy in a sister project.

    Their hooks refuse device ids, and some keep copies of the skills in .claude/skills/ instead of links.
    Only for the current files. Old commits are never copied, and some hold such a port example.
    """
    errors, parts = [], PurePosixPath(name).parts
    if (name == "AGENTS.md" or parts[0] == ".agents") and DEVICE_ID.search(text):
        errors.append("device id, or a port example that looks like one")
    if parts[:2] == (".agents", "skills") and len(parts) > 3 and name.endswith(".md"):
        folder = ROOT.joinpath(".claude", *parts[1:-1])
        for target in re.findall(r"\]\((\.\./[^)#\s]*)", text):
            dest = Path(os.path.normpath(folder / target))
            if not (dest.is_relative_to(ROOT) and dest.exists()):
                errors.append("link that would break in a copy under .claude/skills/")
    return errors


def check_size(name: str, data: bytes) -> list[str]:
    """Gemini reads only the first 24,000 bytes of AGENTS.md, and Codex 32,768. Neither says so (ADR 0010)."""
    if name == "AGENTS.md" and len(data) > RULES_LIMIT:
        return [f"{len(data)} bytes, but Gemini reads only the first {RULES_LIMIT}"]
    return []


def files() -> list[Path]:
    out = git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
    found = []
    for p in out.split("\0"):
        if not p:
            continue
        path = ROOT / p
        if path.is_symlink() or has_outside_symlink(path) or path.is_file():
            found.append(path)
    return found


def check_routes(text: str, policy: dict) -> list[str]:
    """Keep the embedded policy in step with the owner-facing tables (ADR 0011)."""
    def table(header):
        body = text.split("| " + header + " |", 1)[1].split("\n\n", 1)[0]
        return [[cell.strip() for cell in line.split("|")[1:-1]]
                for line in body.splitlines()[2:]]

    def codes(cell):
        return re.findall(r"`([^`]+)`", cell)

    def named(sentence, body, known=None):
        """The routes or plans in a sentence that only some setups need. Ones removed from routes.json are ignored."""
        found = re.search(sentence, body)
        keep = policy["models"] if known is None else known
        return [name for name in codes(found[1]) if name in keep] if found else []

    try:
        rules = text.split("### Choosing a plan\n", 1)[1].split("\n### ", 1)[0]
        one = [plan for plan, limit in policy["limits"].items() if limit == 1]
        three = [plan for plan, limit in policy["limits"].items() if limit == 3]
        two = [plan for plan, limit in policy["limits"].items() if limit == 2]
        if len(one) + len(two) + len(three) != len(policy["limits"]):
            return ["plan limits, pace or overflow differ from routing.md"]
        expected = [f"of {policy['minPace']} or higher", f"is {policy['minPace']} or higher",
                    f"plans below {policy['minPace']}", f"more than {policy['ownSession']}% of its 5-hour window",
                    f"above +{policy['ownPace']} or", f"more than {policy['ownLead']} points above the best other plan",
                    f"by {policy['startPenalty']} points, at most {policy['maxStartPenalty']}",
                    f"With {policy['lowSession']}% or less of its 5-hour window left, a plan has at most one slot, including reviews.",
                    f"within {policy['band']} points"]
        if two:
            expected.append("two on the other plans")
        if (sorted(named(r"one on ((?:`[^`]+`(?:, | and )?)+)", rules, policy["limits"])) != sorted(one)
                or sorted(named(r"three on ((?:`[^`]+`(?:, | and )?)+)", rules, policy["limits"])) != sorted(three)
                or not all(phrase in rules.replace("−", "-") for phrase in expected)
                or named(r"an overflow route \(([^)]*)\)", rules) != policy["overflow"]
                or type(policy["lowSession"]) not in (int, float) or not 0 < policy["lowSession"] <= 100
                or isinstance(policy["startPenalty"], bool) or isinstance(policy["maxStartPenalty"], bool)
                or policy["startPenalty"] <= 0 or policy["maxStartPenalty"] < policy["startPenalty"]):
            return ["plan limits, pace or overflow differ from routing.md"]
        if named(r"((?:`[^`]+`(?:, | and )?)+) also gets? no security hole", text) != policy["noSecurity"]:
            return ["routes without security work differ from routing.md"]
        for plan, name in policy["refresh"].items():
            if plan not in policy["limits"] or policy["models"].get(name, {}).get("plan") != plan:
                return [f"the refresh entry of {plan} in routes.json names no route of that plan"]
        plans = {route: codes(plan)[0] for _, plan, routes in table("Plan") for route in codes(routes)}
        models = {codes(name)[0]: (codes(model)[0], maker, next(iter(codes(trailer)), ""), plans[codes(name)[0]])
                  for name, model, maker, trailer in table("Route")}
        if (models != {name: (m["model"], m["maker"], m["trailer"], m["plan"]) for name, m in policy["models"].items()}
                or len(models) != len(table("Route"))
                or set(plans) != set(models) or set(plans.values()) != set(policy["limits"])):
            return ["route catalog differs from routing.md"]
        rows, low_risk, listed = {}, {}, table("Kind | Task") + table("Kind | Council")
        for kind, title, routes in listed:
            kind_name = codes(kind)[0]
            entries = codes(routes)
            if "lead" in kind and any(r.startswith("hosted-opus@") for r in entries):
                return ["hosted-opus cannot lead"]
            for entry in entries:
                name, effort = entry.split("@")
                if effort not in policy["models"][name]["efforts"]:
                    return ["unknown effort in routing.md"]
            rows[kind_name] = dict(title=title, routes=entries)
            trial = re.findall(r"`([^`]+)`\s*\(low-risk trial\)", routes)
            if trial:
                low_risk[kind_name] = trial
        if policy["rows"] != rows or len(rows) != len(listed):
            return ["job rows or council seats differ from routing.md"]
        if policy.get("lowRiskOnly", {}) != low_risk or any(
                r not in rows.get(k, {}).get("routes", []) for k, rs in low_risk.items() for r in rs):
            return ["low-risk trial routes differ from routing.md"]
    except (IndexError, KeyError, TypeError, ValueError):
        return ["cannot compare route policy with routing.md"]
    return []


def read_pin() -> tuple[str, str]:
    """The Betterleaks version and the checksum of its Linux x64 archive."""
    pin = json.loads(PIN.read_text())
    version, digest = pin.get("version"), pin.get("linux_x64_sha256")
    if not (re.fullmatch(r"\d+\.\d+\.\d+", str(version)) and re.fullmatch(r"[0-9a-f]{64}", str(digest))):
        raise ValueError("malformed pin")
    return version, digest


def check_pin(workflow: str) -> list[str]:
    """CI and the local scan must use the same release of Betterleaks (ADR 0015)."""
    version, digest = read_pin()
    if (re.findall(r"^ *VERSION: *(.*?) *$", workflow, re.M) != [f"'{version}'"]
            or re.findall(r"^ *SHA256: *(.*?) *$", workflow, re.M) != [f"'{digest}'"]):
        return [".github/workflows/ci.yml: Betterleaks version or checksum differs from tools/betterleaks.json"]
    return []


def check_working() -> tuple[list[str], str]:
    errors, checked = [], 0
    routing, workflow = {}, None
    for path in files():
        checked += 1
        name = path.relative_to(ROOT).as_posix()
        if has_outside_symlink(path.parent):
            found = check_private(name) + ["symlink outside the repository"]
        elif path.is_symlink():
            try:
                link = os.readlink(path)
            except OSError:
                found = check_private(name) + ["symlink could not be read"]
            else:
                found = check_stored(name, "120000", link.encode())
        else:
            try:
                data = path.read_bytes()
            except OSError:
                found = check_private(name) + ["file could not be read"]
            else:
                found = check_stored(name, "100644", data) + check_copyable(name, data.decode("utf-8", "replace"))
                found += check_size(name, data)
                if name in (".agents/routing.md", "tools/t3-quota-mcp/routes.json"):
                    routing[name] = data.decode()
                if name == ".github/workflows/ci.yml":
                    workflow = data.decode("utf-8", "replace")
                if name.endswith(".md"):
                    found += check_links(path, data.decode("utf-8", "replace"))
        label = safe_label(name)
        errors += [f"{label}: {e}" for e in found]
    if "tools/t3-quota-mcp/routes.json" in routing:
        errors += check_routes(routing.get(".agents/routing.md", ""), json.loads(routing["tools/t3-quota-mcp/routes.json"]))
    if workflow is not None:
        errors += check_pin(workflow)
    return errors, f"docs: {checked} files checked"


def check_staged() -> tuple[list[str], str]:
    entries = []
    for entry in git("ls-files", "-s", "-z").split("\0"):
        if not entry:
            continue
        meta, _, name = entry.partition("\t")
        mode, sha, stage = meta.split()
        if stage != "0":
            continue
        entries.append((name, mode, sha))
    blobs = read_blobs([sha for _, mode, sha in entries if mode != "160000"])
    errors = []
    for name, mode, sha in entries:
        data = b"" if mode == "160000" else blobs[sha]
        found = check_stored(name, mode, data)
        label = safe_label(name)
        errors += [f"{label}: {e}" for e in found]
    return errors, f"index: {len(entries)} files checked"


def check_commit(sha: str, checked_entries: set[tuple[str, str, str]]) -> list[str]:
    meta = git("show", "-s", "--format=%an <%ae>%n%cn <%ce>%n%B", sha)
    errors = [f"commit {sha[:10]}: {e}" for e in check_private(meta)]
    records = git("diff-tree", "-m", "--root", "-r", "--no-renames", "--no-commit-id", "-z", sha).split("\0")
    pending = []
    for i in range(0, len(records) - 1, 2):  # meta record, then its NUL-terminated path
        fields, name = records[i].split(), records[i + 1]
        if len(fields) < 5 or not fields[0].startswith(":") or not name:
            continue
        mode, new_sha, status = fields[1], fields[3], fields[4]
        if status == "D":
            continue
        key = (name, mode, new_sha)
        if key in checked_entries:
            continue
        checked_entries.add(key)
        if mode == "160000":
            # A submodule reference has no blob in this repository: only its path can leak.
            label = safe_label(name)
            errors += [f"commit {sha[:10]} {label}: {e}" for e in check_private(name)]
            continue
        pending.append(key)
    blobs = read_blobs([new_sha for _, _, new_sha in pending])
    for name, mode, new_sha in pending:
        found = check_stored(name, mode, blobs[new_sha])
        label = safe_label(name)
        errors += [f"commit {sha[:10]} {label}: {e}" for e in found]
    return errors


def peel_and_check_tag(sha: str, seen_tags: set[str]) -> tuple[str, str, list[str]]:
    """Check annotated tag objects and return (target_sha, target_type, errors)."""
    errors, cur, kind = [], sha, ""
    seen_local = set()
    while cur and cur not in seen_local:
        seen_local.add(cur)
        kind = git("cat-file", "-t", cur).strip()
        if kind != "tag":
            break
        tag_text = git("cat-file", "tag", cur)
        header, _, body = tag_text.partition("\n\n")
        if cur not in seen_tags:
            seen_tags.add(cur)
            meta = "\n".join(line for line in header.splitlines() if line.startswith(("tag ", "tagger ")))
            errors += [f"tag {cur[:10]}: {e}" for e in check_private(f"{meta}\n{body}")]
        match = re.search(r"^object ([0-9a-f]+)$", header, re.M)
        cur = match.group(1) if match else ""
    return cur, kind, errors


def scanner_env() -> dict[str, str]:
    """No settings from outside: Betterleaks reads its own variables and some of Git's."""
    env = {k: v for k, v in os.environ.items() if not k.startswith(("BETTERLEAKS_", "GITLEAKS_", "GIT_"))}
    return env | {"GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull, "GIT_CONFIG_NOSYSTEM": "1"}


def find_scanner() -> str:
    """Return the path of the pinned Betterleaks. BETTERLEAKS_BIN is only for the tests."""
    version, _ = read_pin()
    path = os.environ.get("BETTERLEAKS_BIN") or shutil.which("betterleaks")
    if not path:
        found = "it was not found in PATH"
    else:
        try:
            result = subprocess.run([path, "--version"], cwd=ROOT, env=scanner_env(), stdin=subprocess.DEVNULL,
                                    capture_output=True, timeout=60)
        except (OSError, subprocess.SubprocessError):
            found = "the installed one does not start"
        else:
            answer = result.stdout.decode("utf-8", "replace").strip()
            if result.returncode == 0 and answer == version:
                return path
            known = result.returncode == 0 and re.fullmatch(r"v?\d[\w.+-]{0,30}|dev", answer)
            found = f"version {answer} was found" if known else "the installed one gives no version"
    raise Refused(f"Betterleaks {version} must check every push, but {found}. Run: make install-betterleaks")


def scan_with_betterleaks(scanner: str, revision: str) -> list[str]:
    """Scan commits like CI does. Its own output is never shown, because it can name private files."""
    result = subprocess.run([scanner, "git", ".", f"--revision={revision}", *SCAN_FLAGS], cwd=ROOT,
                            env=scanner_env(), stdin=subprocess.DEVNULL, capture_output=True)
    if result.returncode == 0:
        return []
    # Betterleaks ends with 1 both for a finding and for a scan that it could not finish.
    what = ("found a possible secret, or could not finish" if result.returncode == 1
            else f"failed with exit code {result.returncode}")
    flags = " ".join(flag for flag in SCAN_FLAGS if flag != "--silent")
    return [f"Betterleaks {what}. To see where, without the value: betterleaks git . --revision={revision} {flags}"]


def check_pre_push() -> tuple[list[str], str]:
    errors, checked = [], 0
    try:
        scanner = find_scanner()
    except Refused as error:
        errors.append(str(error))
        scanner = None
    revisions, tag_refs = [], set(git("for-each-ref", "--format=%(objectname)", "refs/tags").split())
    seen_commits, seen_tags, checked_entries = set(), set(), set()
    for line in sys.stdin:
        parts = line.split()
        if len(parts) != 4:
            errors.append("pre-push input line must have exactly four fields")
            continue
        _, local_sha, remote_ref, remote_sha = parts
        if not (OBJECT_ID.fullmatch(local_sha) and OBJECT_ID.fullmatch(remote_sha)):
            errors.append("pre-push input line must have two full object ids")
            continue
        if set(local_sha) == {"0"}:
            continue  # deleting a remote ref pushes no content
        errors += [f"destination ref: {e}" for e in check_private(remote_ref)]
        try:
            target_sha, target_kind, tag_errors = peel_and_check_tag(local_sha, seen_tags)
            errors += tag_errors
            if target_kind != "commit":
                errors.append(f"ref {local_sha[:10]} does not point to a commit")
                continue
            # Betterleaks starts at the local tag names. From there it also reads a tag inside a tag.
            if target_sha != local_sha and local_sha not in tag_refs:
                errors.append(f"tag {local_sha[:10]}: push it by its local tag name, so that its message can be scanned")
            revision = target_sha
            if set(remote_sha) != {"0"}:
                base = git("rev-parse", "--verify", "--quiet", remote_sha + "^{commit}").strip()
                revision = f"{base}..{target_sha}"
            commits = git("rev-list", revision).split()
        except (subprocess.CalledProcessError, OSError, ValueError):
            errors.append(f"the commits up to {local_sha[:10]} could not be listed")
            continue
        if revision not in revisions:
            revisions.append(revision)
        for sha in commits:
            if sha in seen_commits:
                continue
            seen_commits.add(sha)
            checked += 1
            errors += check_commit(sha, checked_entries)
    if scanner:
        for revision in revisions:
            errors += scan_with_betterleaks(scanner, revision)
    return errors, f"push: {checked} commits checked"


def check_commit_message(text: str) -> tuple[list[str], str]:
    subject = text.split("\n", 1)[0].strip()
    errors = []
    if not (SUBJECT.match(subject) or GIT_SUBJECT.match(subject)):
        errors.append("commit subject does not follow Conventional Commits")
    errors += check_private(text)
    return [f"commit message: {e}" for e in errors], "commit message checked"


def main() -> int:
    global PERSONAL
    args = sys.argv[1:]
    try:
        PERSONAL = load_personal_patterns()
        if args == ["--staged"]:
            errors, what = check_staged()
        elif args and args[0] == "--pre-push":
            errors, what = check_pre_push()
        elif len(args) == 2 and args[0] == "--commit-msg":
            try:
                text = Path(args[1]).read_text(errors="replace")
            except OSError:
                errors, what = ["commit message: file could not be read"], ""
            else:
                errors, what = check_commit_message(text)
        else:
            errors, what = check_working()
    except Refused as error:
        errors, what = [str(error)], ""
    except (OSError, subprocess.CalledProcessError, ValueError):
        errors, what = ["check failed: a file or Git command could not be read"], ""
    print("\n".join(errors) if errors else f"{what}, no problems found")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
