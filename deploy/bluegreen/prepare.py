#!/usr/bin/env python3
"""冻结本地工作区并生成可审查构建包；不连接服务器，不启动容器。"""
import argparse
import datetime
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tarfile

VERSION = '6.6.6'
PARKED = ['EnableAccountClientPolicyOverrideRetry', 'prepareClientPolicyOverrideRetry',
    'accountClientPolicyOverrideForced', 'removeBodyOverrideBillingAttribution']
ROOT = Path(__file__).resolve().parents[2]


def prepare(output, image_repo='sub2api-b2b'):
    names = subprocess.check_output(['git', 'ls-files', '--cached', '--others', '--exclude-standard', '-z'], cwd=ROOT).decode('utf-8').split('\0')
    prefixes = ('backend/', 'frontend/', 'canvas/web/', 'docs/legal/', 'deploy/bluegreen/')
    exact = {'Dockerfile', '.dockerignore', 'deploy/docker-entrypoint.sh', 'canvas/VERSION', 'canvas/CHANGELOG.md', 'canvas/LICENSE'}
    excluded = {'node_modules', 'target', '.idea', 'bin', 'obj', 'dist', 'vendor', '.git', '.cache', '.gocache', 'coverage', 'data', '__pycache__'}
    files = {}
    for name in sorted(set(names)):
        if not name or not (name.startswith(prefixes) or name in exact):
            continue
        path = Path(name)
        if excluded.intersection(path.parts) or path.name.startswith('.env'):
            continue
        if path.suffix.lower() in {'.key', '.pem', '.pfx', '.p12', '.exe', '.zip', '.gz', '.log', '.pyc'}:
            continue
        if path.name in {'config.yaml', 'config.local.yaml', 'server', 'sub2api', 'main'}:
            continue
        if name.startswith('deploy/bluegreen/') and path.suffix == '.json' and not path.name.endswith('.example.json'):
            continue
        source = ROOT / name
        if not source.is_file():
            continue
        content = source.read_bytes()
        if name.startswith('backend/') and path.suffix in {'.go', '.yaml', '.yml'}:
            for symbol in PARKED:
                if symbol.encode('utf-8') in content:
                    raise RuntimeError('构建源码出现暂缓功能符号：' + name + ': ' + symbol)
        files[name] = hashlib.sha256(content).hexdigest()
    source_hash = hashlib.sha256(json.dumps(files, sort_keys=True, separators=(',', ':')).encode('utf-8')).hexdigest()
    destination = output / source_hash[:16]
    destination.mkdir(parents=True, exist_ok=True)
    dockerfile = (ROOT / 'Dockerfile').read_text(encoding='utf-8')
    anchor = 'FROM ${ALPINE_IMAGE}\n'
    assert dockerfile.count(anchor) == 1
    labels = ('LABEL org.opencontainers.image.version="6.6.6" '
        'com.chyyds.release.source="local-workspace" '
        'com.chyyds.release.snapshot="' + source_hash + '"\n')
    (destination / 'Dockerfile.bluegreen').write_text(dockerfile.replace(anchor, anchor + labels, 1), encoding='utf-8', newline='\n')
    image = image_repo + ':bluegreen-' + source_hash[:16] + '-v666'
    release_id = datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=8))).strftime('%Y%m%d-%H%M%S-') + source_hash[:8]
    plan = {'version': VERSION, 'source_hash': source_hash, 'image': image, 'release_id': release_id, 'source': 'local-workspace',
        'build_command': ['docker', 'build', '-f', 'Dockerfile.bluegreen', '--build-arg', 'VERSION=6.6.6',
            '--build-arg', 'COMMIT=workspace-' + source_hash[:12], '-t', image, '.']}
    for name, value in [('source-manifest.json', files), ('build-plan.json', plan)]:
        (destination / name).write_text(json.dumps(value, ensure_ascii=False, indent=2), encoding='utf-8', newline='\n')
    with tarfile.open(destination / 'workspace-source.tar.gz', 'w:gz') as archive:
        for name, expected in files.items():
            # 冻结后只打包这份工作区，不读取历史验收目录、GitHub 或保留补丁。
            if hashlib.sha256((ROOT / name).read_bytes()).hexdigest() != expected:
                raise RuntimeError('打包期间源码变化：' + name)
            archive.add(ROOT / name, arcname=name, recursive=False)
        archive.add(destination / 'Dockerfile.bluegreen', arcname='Dockerfile.bluegreen')
    for name, expected in files.items():
        if hashlib.sha256((ROOT / name).read_bytes()).hexdigest() != expected:
            raise RuntimeError('打包期间源码变化：' + name)
    return destination, plan


if __name__ == '__main__':
    sys.stdout.reconfigure(encoding='utf-8')
    sys.stderr.reconfigure(encoding='utf-8')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, default=ROOT / '.codex/bluegreen/packages')
    parser.add_argument('--image-repo', default='sub2api-b2b', help='镜像仓库名（ToB 默认 sub2api-b2b，ToC 可传 sub2api-toc）')
    args = parser.parse_args()
    destination, plan = prepare(args.output, image_repo=args.image_repo)
    print('仅生成本地构建包：' + str(destination))
    print('镜像标签：' + plan['image'])
