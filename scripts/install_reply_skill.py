"""Install the repository's reply format skill into the current user's global skills."""
import argparse
from pathlib import Path
import shutil

source=Path(__file__).resolve().parents[1]/'skills/feishu-reply/SKILL.md'
p=argparse.ArgumentParser();p.add_argument('--target',type=Path,default=Path.home()/'.agents/skills/feishu-reply');p.add_argument('--check',action='store_true');args=p.parse_args()
target=args.target/'SKILL.md'
if args.check:
    if not target.is_file() or target.read_bytes()!=source.read_bytes():raise SystemExit('global reply skill differs or is missing')
else:
    if target.exists() and target.read_bytes()!=source.read_bytes():
        body=target.read_text()
        if 'name: feishu-reply' not in body or '# 飞书回复格式' not in body:raise SystemExit('existing unrelated skill is preserved')
    target.parent.mkdir(parents=True,exist_ok=True)
    shutil.copyfile(source,target)
print('global reply skill verified:',target)
