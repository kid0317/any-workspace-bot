"""Install the current group's configuration skill in the user's global skills."""
import argparse
from pathlib import Path
import shutil

source = Path(__file__).resolve().parents[1] / 'skills/anybot-channel-profile/SKILL.md'
p = argparse.ArgumentParser()
p.add_argument('--target', type=Path, default=Path.home()/'.agents/skills/anybot-channel-profile')
p.add_argument('--check', action='store_true')
args = p.parse_args()
target = args.target/'SKILL.md'
if args.check:
    if not target.is_file() or target.read_bytes() != source.read_bytes():
        raise SystemExit('global channel profile skill differs or is missing')
else:
    if target.exists() and 'name: anybot-channel-profile' not in target.read_text():
        raise SystemExit('existing unrelated skill is preserved')
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(source, target)
print('global channel profile skill verified')
