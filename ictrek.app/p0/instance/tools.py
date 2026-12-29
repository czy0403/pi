#!/usr/bin/python3 -I
"""Inspect immutable image tools. Never execute a user's PATH override."""
import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path('/opt/vi-tools')
SPEC = json.loads((ROOT / 'tools.yaml').read_text())
LOCK = ROOT / 'tools.lock.json'
CLEAN = {'PATH': '/usr/local/bin:/usr/bin:/bin', 'LANG': 'C', 'HOME': '/nonexistent'}


def run(*args):
    result = subprocess.run(args, env=CLEAN, cwd='/', timeout=10, check=True,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    return result.stdout.strip()


def inspect(tool):
    path = Path(tool['path'])
    output = run(str(path), tool['probe'])
    version = re.search(r'\d+\.\d+(?:\.\d+)*(?:p\d+)?', output).group()
    if tool['name'] == 'zip':
        version = re.search(r'This is Zip ([\d.]+)', output).group(1)
    policy = tool['policy']
    if policy != 'system' and not (version.startswith(policy[:-1]) if policy.endswith('.x') else version == policy):
        raise ValueError('unexpected version ' + version)
    package = run('/usr/bin/dpkg-query', '-W', '-f=${Version}', tool['package']) if tool['source'] == 'Debian' else version
    with path.open('rb') as file:
        digest = hashlib.file_digest(file, 'sha256').hexdigest()
    return dict(tool, version=version, packageVersion=package, sha256=digest)


def main(command):
    if command == 'record':
        arch = run('/usr/bin/dpkg', '--print-architecture')
        if arch not in SPEC['architectures']:
            sys.exit('unsupported tool architecture')
        data = {'arch': arch, 'os': platform.freedesktop_os_release()['PRETTY_NAME'],
                'image': os.environ['IMAGE_VERSION'], 'tools': [inspect(t) for t in SPEC['tools']]}
        LOCK.write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n')
        return
    data = json.loads(LOCK.read_text())
    if command == 'docs':
        print('# Vi Roam 预装工具\n\n', data['image'], data['arch'], data['os'])
        print('\n|命令|版本|来源|用途|许可证|\n|---|---|---|---|---|')
        for t in data['tools']:
            print('| [{name}]({homepage}) {probe} | {version} | [{source}]({repository}) | {purpose} | {license} |'.format(**t))
        return
    if command == 'outdated':
        # Check a published candidate manifest without changing the installation.
        if len(sys.argv) != 3:
            sys.exit('tools outdated PATH_TO_NEW_TOOLS_LOCK_JSON')
        new = json.loads(Path(sys.argv[2]).read_text())
        if new['arch'] != data['arch']:
            sys.exit('architecture mismatch')
        versions = {t['name']: t['packageVersion'] for t in new['tools']}
        for t in data['tools']:
            v = versions.get(t['name'])
            if v and subprocess.call(['/usr/bin/dpkg', '--compare-versions', t['packageVersion'], 'lt', v]) == 0:
                print(t['name'], t['packageVersion'], '->', v)
        return
    if command not in ('list', 'check', 'verify', 'export'):
        sys.exit('tools list|check|verify|export|outdated <new-lock>')
    failed = False
    for t in data['tools']:
        active = shutil.which(t['name'])
        t['active'] = active if active == t['path'] else ('override' if active else 'missing')
        t['status'] = 'installed'
        if command != 'list':
            try:
                live = inspect(t)
                t['status'] = 'ok' if live['version'] == t['version'] and (
                    command == 'check' or live['sha256'] == t['sha256'] and live['packageVersion'] == t['packageVersion']
                ) else 'changed'
            except (OSError, ValueError, AttributeError, subprocess.SubprocessError):
                t['status'] = 'failed'
            failed |= t['status'] != 'ok'
        if command != 'export':
            print(*(t[k] for k in ('name', 'version', 'source', 'active', 'status')))
    if command == 'export':
        print(json.dumps(data, ensure_ascii=False))
    elif failed:
        sys.exit(1)


if __name__ == '__main__':
    main(sys.argv[1] if len(sys.argv) > 1 else 'list')
