#!/usr/bin/env python3
"""Check publishable files, obvious secret patterns and local Markdown links.

This is a focused repository check, not proof that every possible secret is absent.
Only paths/line numbers are printed, never matching values.
"""
import argparse
import json
from pathlib import Path
import re
import subprocess
import sys
from urllib.parse import unquote

ROOT = Path(__file__).resolve().parents[1]
PATTERNS = {
    'github-token': re.compile(r'\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,})\b'),
    'cloud-access-key': re.compile(r'\b(?:AKIA[0-9A-Z]{16}|LTAI[0-9A-Za-z]{16,})\b'),
    'private-key-material': re.compile(r'-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----\s+[A-Za-z0-9+/]{32,}'),
    'personal-workspace-path': re.compile(r'/root/(?:course|child|health|investment|any_workspace_bot|codex_workspace_bot)(?:/|\b)'),
    'real-feishu-id': re.compile(r'\b(?:cli|oc|ou|om)_[a-f0-9]{16,}\b'),
}
PRIVATE_PARTS = {'.private', '.runtime', 'runtime', 'node_modules', '__pycache__', '.venv'}


def private_path(name):
    path = Path(name)
    return bool(set(path.parts) & PRIVATE_PARTS or path.suffix in ('.pem', '.key', '.bundle') or path.name in ('config.yaml', 'env', '.env'))


def public_files():
    raw = subprocess.check_output(['git', 'ls-files', '--cached', '--others', '--exclude-standard', '-z'], cwd=ROOT)
    return sorted(set(p for p in raw.decode().split('\0') if p and (ROOT/p).is_file()))


def ignored_paths(files):
    """Also catch force-added private files covered by the ignore rules."""
    if not files:
        return []
    result = subprocess.run(
        ['git', '-c', 'core.excludesFile=/dev/null', 'check-ignore', '--no-index', '--stdin', '-z'],
        cwd=ROOT, input=('\0'.join(files)+'\0').encode(), capture_output=True, check=False)
    if result.returncode not in (0, 1):
        raise RuntimeError('git ignore check failed')
    return [p for p in result.stdout.decode().split('\0') if p]


def inspect(files):
    findings = [{'path': p, 'rule': 'ignored-file-in-public-tree'} for p in ignored_paths(files)]
    for name in files:
        path = Path(name)
        if private_path(name):
            findings.append({'path': name, 'rule': 'private-file'})
            continue
        raw = (ROOT/path).read_bytes()
        if b'\0' in raw:
            findings.append({'path': name, 'rule': 'unexpected-binary'})
            continue
        body = raw.decode('utf-8', errors='replace')
        for rule, pattern in PATTERNS.items():
            # The scanner's patterns describe what it detects, not live values.
            if name == 'scripts/check_public_tree.py':
                continue
            for match in pattern.finditer(body):
                findings.append({'path': name, 'line': body.count('\n', 0, match.start())+1, 'rule': rule})
        if path.suffix.lower() != '.md':
            continue
        prose = re.sub(r'^```.*?^```[^\n]*', '', body, flags=re.M | re.S)
        for target in re.findall(r'\[[^\]\n]+\]\(([^)\n]+)\)', prose):
            target = target.strip().strip('<>').split('#', 1)[0]
            if not target or re.match(r'^[a-zA-Z][a-zA-Z0-9+.-]*:', target):
                continue
            dest = (ROOT/path.parent/unquote(target)).resolve()
            if not dest.exists():
                findings.append({'path': name, 'rule': 'broken-markdown-link', 'target': target})
        if len(re.findall(r'^```', body, re.M)) % 2:
            findings.append({'path': name, 'rule': 'unclosed-code-fence'})
    return findings


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--history', action='store_true', help='also check all commits reachable from HEAD (run only on the clean publish branch)')
    args = parser.parse_args()
    files = public_files()
    findings = inspect(files)
    if args.history:
        commits = subprocess.check_output(['git', 'rev-list', 'HEAD'], cwd=ROOT, text=True).splitlines()
        for commit in commits:
            names = subprocess.check_output(['git', 'ls-tree', '-r', '--name-only', '-z', commit], cwd=ROOT).decode().split('\0')
            names = list(filter(None, names))
            findings.extend({'commit': commit, 'path': name, 'rule': 'ignored-file-in-history'} for name in ignored_paths(names))
            for name in names:
                if private_path(name):
                    findings.append({'commit': commit, 'path': name, 'rule': 'private-file'})
                    continue
                raw = subprocess.check_output(['git', 'show', commit+':'+name], cwd=ROOT)
                if b'\0' in raw:
                    findings.append({'commit': commit, 'path': name, 'rule': 'unexpected-binary'})
                    continue
                for rule, pattern in PATTERNS.items():
                    if name!='scripts/check_public_tree.py' and pattern.search(raw.decode('utf-8', errors='replace')):
                        findings.append({'commit': commit, 'path': name, 'rule': rule})
    print(json.dumps({'files_checked': len(files), 'ok': not findings, 'findings': findings}, ensure_ascii=False, indent=2))
    return 1 if findings else 0


if __name__ == '__main__':
    sys.exit(main())
