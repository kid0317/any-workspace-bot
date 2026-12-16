#!/usr/bin/env python3
"""Create a private standalone installation. Never overwrite existing files."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
CODEX_VERSION = '0.166.0'


def literal(name, value):
    if any(c in value for c in '\r\n\0'):
        raise ValueError('credentials must be single-line literal values')
    return name + '="' + value + '"\n'


def codex_profile(args, directory):
    if not args.codex_model or any(c.isspace() for c in args.codex_model):
        raise ValueError('an explicit model ID without whitespace is required')
    executable = shutil.which(args.codex_command)
    if not executable:
        raise ValueError('Codex CLI not installed; install @openai/codex@' + CODEX_VERSION + ' or omit --codex-model for database-only setup')
    executable = str(Path(executable).absolute())
    version = subprocess.run([executable, '--version'], capture_output=True, text=True, check=True, timeout=15).stdout.strip()
    if version != 'codex-cli ' + CODEX_VERSION:
        raise ValueError('unsupported Codex CLI version; expected ' + CODEX_VERSION)
    auth = args.auth_root.expanduser().resolve()
    return {
        'engine': 'codex', 'provider': 'openai', 'model': args.codex_model,
        'runtime_executable': executable, 'runtime_version': CODEX_VERSION,
        'runtime_sha256': hashlib.sha256(Path(executable).read_bytes()).hexdigest(),
        'connection_mode': 'native_login', 'api_protocol': 'responses',
        'auth_mode': 'local_login', 'auth_state_dir': str(auth),
        'native_state_dir': str(auth), 'credential_version': 'native-login-v1',
        'state_root': str(directory / 'state'), 'permission_policy': 'local-full-v1',
        'memory_policy': 'session-only-v1', 'reasoning_effort': 'high',
        'tool_catalog': 'feishu28-schedule3-history3-v1',
    }


def initialize(args):
    directory = args.directory.expanduser().resolve()
    paths = [directory / name for name in ('config.yaml', 'env', 'mysql.env')]
    if any(p.exists() or p.is_symlink() for p in paths):
        raise ValueError('installation files already exist; preserved without changes')
    if not re.fullmatch(r'[A-Za-z][A-Za-z0-9_]{0,63}', args.database) or args.database.lower() in ('mysql', 'sys', 'information_schema', 'performance_schema'):
        raise ValueError('choose a dedicated application database name')
    if not re.fullmatch(r'[A-Za-z][A-Za-z0-9_]{0,31}', args.db_user):
        raise ValueError('database user must use letters, digits or underscores')
    if not 1 <= args.db_port <= 65535:
        raise ValueError('invalid MySQL port')
    password = os.environ.get('ANYBOT_DB_PASSWORD') or secrets.token_hex(24)
    root_password = secrets.token_hex(32)
    env = literal('ANYBOT_DB_PASSWORD', password) + literal('ANYBOT_TOOL_RESULT_KEY', base64.b64encode(secrets.token_bytes(32)).decode())
    # Docker --env-file / Compose format: raw: no shell quoting or expansion.
    mysql_env = ''.join(k + '=' + v + '\n' for k, v in (
        ('MYSQL_DATABASE', args.database), ('MYSQL_USER', args.db_user),
        ('MYSQL_PASSWORD', password), ('MYSQL_ROOT_PASSWORD', root_password)))
    # JSON is a YAML subset understood by the application's strict YAML parser.
    config = {
        'server': {'listen': args.listen},
        'database': {'host': args.db_host, 'port': args.db_port, 'name': args.database,
                     'user': args.db_user, 'password_env': 'ANYBOT_DB_PASSWORD',
                     'max_open_conns': 10, 'max_idle_conns': 5},
        'logging': {'directory': str(directory / 'logs'), 'level': 'info'},
        'runtime': {'mode': 'db-only', 'observe_for': '0s'},
        'timeouts': {'run': '5h', 'model_request': '5h', 'startup': '2m'},
        'engine_profiles': {}, 'app_profiles': {}, 'model_catalog': {},
        'schedule': {'scripts_enabled': False}, 'voice_output': {'enabled': False},
    }
    if args.codex_model:
        config['engine_profiles']['codex-native'] = codex_profile(args, directory)
        config['model_catalog']['openai/' + args.codex_model] = {
            'inputs': ['text'], 'file_access': 'local_tools',
        }
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(directory, 0o700)
    for path, body in zip(paths, (json.dumps(config, indent=2, ensure_ascii=False) + '\n', env, mysql_env)):
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, 'w') as stream:
            stream.write(body)
    return {'created': [str(p) for p in paths], 'mode': 'db-only',
            'database': args.database, 'profiles': list(config['engine_profiles']),
            'credentials_generated': True, 'native_login_performed': False}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', type=Path, default=ROOT / '.private/dev')
    parser.add_argument('--database', default='any_workspace_bot')
    parser.add_argument('--db-user', default='anybot')
    parser.add_argument('--db-host', default='127.0.0.1')
    parser.add_argument('--db-port', type=int, default=3306)
    parser.add_argument('--listen', default='127.0.0.1:18080')
    parser.add_argument('--codex-model', help='explicit model ID available to your Codex account')
    parser.add_argument('--codex-command', default='codex')
    parser.add_argument('--auth-root', type=Path, default=Path.home() / '.codex')
    parser.add_argument('--profile-only', action='store_true', help='print a Codex Profile spec without writing config, keys or login state')
    args = parser.parse_args()
    try:
        value = codex_profile(args, args.directory.expanduser().resolve()) if args.profile_only else initialize(args)
        print(json.dumps(value, ensure_ascii=False, indent=2))
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        # Do not print failed subprocess args, env or filesystem contents.
        message = str(exc) if isinstance(exc, ValueError) else 'setup dependency or filesystem operation failed'
        print('setup_error: ' + message, file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
