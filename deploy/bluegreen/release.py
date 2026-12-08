#!/usr/bin/env python3
"""ToB 蓝绿发布。默认只读预检；只在目标主机显式执行 prepare/activate/retire/rollback 时修改运行环境。"""
from __future__ import annotations

import argparse
import contextlib
import copy
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import urllib.request


class ReleaseError(RuntimeError):
    pass


# 与应用既有迁移执行器一致的两组历史换行差异，必须单独审查后显式启用。
# 不接受任意校验值替换，不更新 schema_migrations，也不执行迁移 SQL。
KNOWN_LINE_ENDING_CHECKSUMS = {
    '248_koko_video_tasks.sql': ('3d9397deba9829473ceae9a8c10f16d8ee5d968d0bc73c1c376e9ae9d5cdf60f', 'c96a3ab8c1a61229fa22c6bb4dc3d7c51893bc0b2e50f75b1ff59203bfe214d8'),
    '249_koko_video_group_gate.sql': ('15ffeee8a30332c5bd2dae1f1bffe11e6a639a71546bb89ce2ec0b3ae5273d8a', 'd488ad7125ffdc93d7a878967e79c666819644dad1c328519874fdc013f47edc'),
}


def require(condition, message):
    if not condition:
        raise ReleaseError(message)


def digest(content):
    return hashlib.sha256(content).hexdigest()


def read_json(path):
    return json.loads(Path(path).read_text(encoding='utf-8'))


def atomic_write(path, content, mode=0o600):
    """同目录替换，Nginx 的目录挂载能看到新文件；保留原配置文件权限。"""
    path = Path(path)
    temporary = path.with_name(path.name + '.bluegreen.tmp')
    require(not temporary.exists(), '存在未完成的临时写入，请先检查：' + str(temporary))
    if path.exists():
        mode = path.stat().st_mode & 0o777
    try:
        with temporary.open('xb') as out:
            os.chmod(temporary, mode)
            out.write(content)
            out.flush()
            os.fsync(out.fileno())
        os.replace(temporary, path)
    finally:
        temporary.unlink(missing_ok=True)


def save_json(path, value):
    atomic_write(path, json.dumps(value, ensure_ascii=False, indent=2).encode('utf-8'))


class Docker:
    def __call__(self, *args, timeout=60):
        result = subprocess.run(['docker', *map(str, args)], capture_output=True, timeout=timeout)
        # Compose 的有效配置包含凭证，不能将失败输出直接打印到日志。
        require(result.returncode == 0, 'Docker 操作失败：' + ' '.join(map(str, args[:3])))
        return result.stdout.decode('utf-8')

    def inspect(self, name):
        return json.loads(self('inspect', name))[0]

    def control(self, name, action='status'):
        return json.loads(self('exec', name, '/app/sub2api', '--deployment', action))

    def connections(self, name):
        # 首次上线旧版本没有控制接口，从其网络命名空间读取入站 8080 连接。
        # CLOSE_WAIT 同样算未排空；不能只看 HTTP 请求数而漏掉 WebSocket。
        script = "awk 'FNR>1 && $2 ~ /:1F90$/ && ($4==\"01\" || $4==\"08\") {n++} END {print n+0}' /proc/net/tcp /proc/net/tcp6"
        return int(self('exec', name, 'sh', '-c', script).strip())


def smoke_request(port, spec, streaming):
    """执行小额普通与流式业务验收，凭证只从受限本地文件读取，不写入发布状态。"""
    path = spec['path']
    require(path.startswith('/v1/') or path.startswith('/v1beta/'), '验收路径必须是业务 API')
    body = copy.deepcopy(spec['body'])
    body['stream'] = streaming
    headers = dict(spec['headers'])
    headers['Content-Type'] = 'application/json'
    request = urllib.request.Request('http://127.0.0.1:' + str(port) + path,
        data=json.dumps(body, ensure_ascii=False).encode('utf-8'), headers=headers, method='POST')
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(request, timeout=spec.get('timeout_seconds', 60)) as response:
        require(response.status == 200, '业务验收返回非 200')
        content = response.read(2 * 1024 * 1024 + 1)
        require(len(content) <= 2 * 1024 * 1024, '业务验收响应过大')
        text = content.decode('utf-8')
        def output_text(value):
            if isinstance(value, list):
                return ''.join(output_text(item) for item in value)
            if not isinstance(value, dict):
                return ''
            parts = []
            for key, item in value.items():
                if key in ['text', 'content', 'delta'] and isinstance(item, str):
                    parts.append(item)
                elif isinstance(item, (dict, list)):
                    parts.append(output_text(item))
            return ''.join(parts)
        if streaming:
            require('text/event-stream' in response.headers.get('Content-Type', ''), '未收到 SSE 响应')
            require(any(marker in text for marker in spec['stream_end_markers']), '流式响应未正常结束')
            require(not re.search(r'event:\s*error|"type"\s*:\s*"error"', text), '流式响应包含错误')
            parts = []
            for line in text.splitlines():
                if not line.startswith('data:'):
                    continue
                data = line[5:].strip()
                if data == '[DONE]':
                    continue
                event = json.loads(data)
                require(isinstance(event, dict) and 'error' not in event, '流式响应包含错误')
                parts.append(output_text(event))
            # 模型可能把 OK 分成两个 token，必须按解码后的输出检查，不能搜索原始 SSE 文本。
            require(spec['expected_text'] in ''.join(parts), '业务验收未收到预期文本')
        else:
            result = json.loads(text)
            require('error' not in result and result.get('type') != 'error', '普通响应包含错误')
            require(spec['expected_text'] in output_text(result), '业务验收未收到预期文本')


class Release:
    def __init__(self, config, docker=None, sleep=time.sleep, clock=time.monotonic, smoke=smoke_request):
        self.cfg = config
        require(re.fullmatch(r'[0-9a-f]{64}', config['source_hash']) is not None, '源码摘要格式错误')
        self.release_id = config.get('release_id', config['source_hash'][:16])
        require(re.fullmatch(r'[a-z0-9][a-z0-9-]{0,39}', self.release_id) is not None, '发布标识必须是最多40位小写字母、数字或连字符')
        self.root = Path(config['state_dir'])
        self.run_dir = self.root / self.release_id
        self.state_path = self.run_dir / 'state.json'
        self.docker = docker or Docker()
        self.sleep, self.clock, self.smoke = sleep, clock, smoke

    def state(self):
        require(self.state_path.exists(), '尚未准备候选版本')
        state = read_json(self.state_path)
        require(state['source_hash'] == self.cfg['source_hash'], '发布配置的源码摘要与已有状态不一致')
        return state

    def save(self, state):
        save_json(self.state_path, state)

    def verify_domains(self):
        # 未配置时保持历史 ToB 双域名默认值，支持通过配置泛化到 ToC 等单/多域名站点。
        domains = self.cfg.get('verify_domains')
        if domains is None:
            return ['token.chyyds.com', 'api-token.chyyds.com']
        require(isinstance(domains, list) and len(domains) >= 1 and all(isinstance(d, str) and d.strip() for d in domains),
            'verify_domains 必须为非空域名数组')
        return [d.strip() for d in domains]

    def config_paths(self):
        paths = [Path(p) for p in self.cfg['nginx_config_paths']]
        if 'verify_domains' not in self.cfg:
            require(len(paths) == 2 and len(set(paths)) == 2, '必须同时指定 ToB 主域名和直连域名的配置')
        else:
            require(len(paths) >= 1 and len(set(paths)) == len(paths), 'nginx_config_paths 不能为空且不能重复')
        return paths

    def nginx_check(self):
        self.docker('exec', self.cfg['nginx_container'], 'nginx', '-t')

    def nginx_reload(self):
        self.docker('exec', self.cfg['nginx_container'], 'nginx', '-s', 'reload')

    def verify_routes(self, instance):
        health_path = self.cfg.get('health_path', '/health')
        for domain in self.verify_domains():
            # 从入口容器本地 TLS 访问，检查实际响应实例，不能仅凭配置文本宣称切流成功。
            result = self.docker('exec', self.cfg['nginx_container'], 'sh', '-c',
                'wget -S -q -T 5 --no-check-certificate --header="Host: ' + domain +
                '" -O /dev/null https://127.0.0.1' + health_path + ' 2>&1')
            require(re.search(r'X-Sub2api-Instance:\s*' + re.escape(instance) + r'\s*(?:\r?\n|$)', result, re.I),
                '实际入口尚未转发到候选实例：' + domain)

    def wait_routes(self, instance):
        deadline = self.clock() + 15
        while True:
            try:
                self.verify_routes(instance)
                return
            except ReleaseError:
                if self.clock() >= deadline:
                    raise
                # Nginx reload 返回时新 worker 可能尚未接管监听端口，保留短暂观察窗口。
                self.sleep(1)

    def current(self):
        path = self.root / 'active.json'
        return read_json(path)['container'] if path.exists() else self.cfg['initial_container']

    def migrations(self):
        query = "SELECT coalesce(json_object_agg(filename, checksum),'{}'::json) FROM schema_migrations"
        # SQL 作为独立位置参数传入，避免 '{}' 等字符串被嵌套 shell 引号吞掉。
        output = self.docker('exec', self.cfg['postgres_container'], 'sh', '-c',
            'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At -v ON_ERROR_STOP=1 -c "$1"',
            'bluegreen-migrations', query)
        return json.loads(output)

    def verify_migrations(self, expected):
        actual = self.migrations()
        reviewed = self.cfg.get('reviewed_line_ending_checksums', [])
        require(isinstance(reviewed, list) and all(isinstance(name, str) and name in KNOWN_LINE_ENDING_CHECKSUMS for name in reviewed),
            '历史换行审查名单包含未知迁移')
        require(set(actual) == set(expected), '数据库与候选迁移摘要不同，须另行评估兼容迁移')
        compatible = []
        for name, checksum in expected.items():
            if actual[name] == checksum:
                continue
            # 默认严格拒绝；只有名称、数据库旧值、候选当前值三者精确匹配才能通过。
            require(name in reviewed and KNOWN_LINE_ENDING_CHECKSUMS.get(name) == (actual[name], checksum),
                '数据库与候选迁移摘要不同，须另行评估兼容迁移：' + name)
            compatible.append(name)
        return actual, sorted(compatible)

    def preflight(self):
        old = self.docker.inspect(self.current())
        require(old['State']['Running'], '当前服务未运行，拒绝按蓝绿路径操作')
        image = json.loads(self.docker('image', 'inspect', self.cfg['image']))[0]
        labels = image['Config'].get('Labels') or {}
        require(labels.get('com.chyyds.release.source') == 'local-workspace', '镜像必须由本地工作区构建')
        require(labels.get('com.chyyds.release.snapshot') == self.cfg['source_hash'], '镜像与冻结源码不一致')
        require(labels.get('org.opencontainers.image.version') == '6.6.6', '应用版本必须保持 6.6.6')
        manifest = json.loads(self.docker('run', '--rm', '--network', 'none', '--read-only',
            '--entrypoint', '/app/sub2api', self.cfg['image'], '--deployment-manifest'))
        require(manifest.get('capability') == 'blue-green-v1' and manifest.get('version') == '6.6.6', '候选镜像缺少蓝绿修复')
        # 快速蓝绿路径不执行新迁移，也不接受未经核实的历史 checksum 差异。
        database_migrations, line_ending_compatibility = self.verify_migrations(manifest['migrations'])
        base = json.loads(self.docker('compose', '-p', self.cfg['project'], '-f', self.cfg['compose_path'],
            'config', '--format', 'json'))
        old_name = old['Name'].lstrip('/')
        upstream = old_name + ':8080'
        nginx = {str(path): path.read_bytes().decode('utf-8') for path in self.config_paths()}
        require(all(upstream in text for text in nginx.values()), '入口配置未全部指向当前容器，拒绝覆盖')
        combined_nginx = '\n'.join(nginx.values())
        for domain in self.verify_domains():
            require(re.search(r'\bserver_name\b[^;]*\b' + re.escape(domain) + r'\b[^;]*;', combined_nginx),
                '站点域名配置不完整：' + domain)
        self.nginx_check()
        # 每次使用唯一容器名，避免 Nginx Docker DNS 缓存复用旧槽位地址。
        old_ports = old['HostConfig']['PortBindings'].get('8080/tcp') or []
        occupied = {int(p['HostPort']) for p in old_ports}
        port = next((p for p in self.cfg['slot_ports'] if p not in occupied), None)
        require(port is not None, '没有可用的另一个发布端口')
        name = self.cfg.get('candidate_prefix', 'sub2api-b2b-bg-') + self.release_id
        require(name != old_name, '不能用当前发布快照覆盖自身')
        return {'phase': 'preflight', 'old': old_name, 'old_id': old['Id'], 'image_id': image['Id'],
            'candidate': name, 'port': port, 'nginx_before': nginx, 'compose_hash': digest(Path(self.cfg['compose_path']).read_bytes()),
            'migrations': manifest['migrations'], 'database_migrations': database_migrations,
            'line_ending_compatibility': line_ending_compatibility, 'source_hash': self.cfg['source_hash'],
            'legacy_old': old_name == self.cfg['initial_container'] and
                'SERVER_DEPLOYMENT_CONTROL_ENABLED=true' not in old.get('Config', {}).get('Env', [])}, base

    def candidate_compose(self, state, base):
        service = copy.deepcopy(base['services'][self.cfg['service']])
        for key in ['depends_on', 'links', 'profiles', 'build', 'pull_policy']:
            service.pop(key, None)
        require(service.get('network_mode') != 'host', '候选应用不能使用宿主机网络')
        service['image'] = state['image_id']
        service['container_name'] = state['candidate']
        service['ports'] = [{'target': 8080, 'published': str(state['port']), 'host_ip': '127.0.0.1', 'protocol': 'tcp'}]
        service['stop_grace_period'] = '3630s'
        env = service.setdefault('environment', {})
        require(env.get('JWT_SECRET') and env.get('TOTP_ENCRYPTION_KEY'), '缺少固定的登录或 TOTP 密钥')
        env.update(SERVER_SHUTDOWN_TIMEOUT='3600', SERVER_DEPLOYMENT_CONTROL_ENABLED='true',
            SERVER_DEPLOYMENT_STANDBY='true', SUB2API_DEPLOYMENT_INSTANCE=state['candidate'])
        # 不能把原应用的别名带入候选，否则 Docker DNS 会提前把线上请求分给候选。
        networks = service.get('networks') or {}
        require(isinstance(networks, dict) and networks, '需要显式的应用网络')
        for value in networks.values():
            if value is not None:
                value.pop('aliases', None)
                value.pop('ipv4_address', None)
                value.pop('ipv6_address', None)
        external = {key: {'external': True, 'name': base['networks'][key]['name']} for key in networks}
        # 渲染后的相对路径已由 Compose 转成绝对路径；重用挂载，不克隆生产数据库或 Redis。
        volumes = {k: {'external': True, 'name': v['name']} for k, v in base.get('volumes', {}).items()}
        return {'services': {'candidate': service}, 'networks': external, 'volumes': volumes}

    def prepare(self):
        state, base = self.preflight()
        if self.state_path.exists():
            previous = self.state()
            require(previous['phase'] == 'preparing', '此发布标识已有状态，请继续原流程；相同源码再次发布须使用新的 release_id')
            for key in ['old', 'old_id', 'image_id', 'port', 'nginx_before', 'compose_hash', 'migrations', 'database_migrations', 'line_ending_compatibility']:
                require(previous[key] == state[key], '重试准备前运行环境已变化：' + key)
        self.root.mkdir(parents=True, exist_ok=True, mode=0o700)
        os.chmod(self.root, 0o700)
        self.run_dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        compose = self.candidate_compose(state, base)
        save_json(self.run_dir / 'candidate.json', compose)
        state['phase'] = 'preparing'
        self.save(state)
        self.docker('compose', '-p', self.cfg.get('compose_project_prefix', 'tob-bg-') + self.release_id,
            '-f', self.run_dir / 'candidate.json',
            'up', '-d', '--no-deps', '--no-build', '--pull', 'never', 'candidate')
        deadline = self.clock() + self.cfg.get('startup_timeout_seconds', 180)
        while True:
            try:
                status = self.docker.control(state['candidate'])
                require(status['ready'] and not status['background_enabled'], '候选未就绪或后台任务未暂停')
                break
            except (ReleaseError, OSError, ValueError):
                require(self.clock() < deadline, '候选启动超时；旧实例和入口未改动，保留候选供检查')
                self.sleep(1)
        spec = read_json(self.cfg['smoke_request_path'])
        self.smoke(state['port'], spec, False)
        self.smoke(state['port'], spec, True)
        require(self.docker.inspect(state['old'])['Id'] == state['old_id'], '准备期间旧容器发生变化')
        state['phase'] = 'ready'
        state['candidate_id'] = self.docker.inspect(state['candidate'])['Id']
        self.save(state)
        return state

    def verify_unchanged(self, state, switched=False):
        require(self.docker.inspect(state['old'])['Id'] == state['old_id'], '旧容器已被其他操作替换')
        candidate = self.docker.inspect(state['candidate'])
        require(candidate['Id'] == state['candidate_id'] and candidate['Image'] == state['image_id'], '候选容器已变化')
        image = json.loads(self.docker('image', 'inspect', self.cfg['image']))[0]
        require(image['Id'] == state['image_id'], '镜像标签指向已变化')
        require(digest(Path(self.cfg['compose_path']).read_bytes()) == state['compose_hash'], '原 Compose 已被修改')
        for path, before in state['nginx_before'].items():
            expected = before.replace(state['old'] + ':8080', state['candidate'] + ':8080') if switched else before
            require(Path(path).read_bytes().decode('utf-8') == expected, '代理配置已被其他操作修改：' + path)

    def restore(self, state):
        for path, before in state['nginx_before'].items():
            actual = Path(path).read_bytes().decode('utf-8')
            require(actual in [before, before.replace(state['old'] + ':8080', state['candidate'] + ':8080')],
                '代理配置存在外部修改，停止自动恢复：' + path)
        for path, before in state['nginx_before'].items():
            atomic_write(path, before.encode('utf-8'))
        self.nginx_check()
        self.nginx_reload()

    def activate(self):
        state = self.state()
        require(state['phase'] == 'ready', '候选尚未完成验收')
        self.verify_unchanged(state)
        # 保存并比较原始数据库摘要，兼容判定不能掩盖候选准备后发生的任何元数据修改。
        require(self.migrations() == state.get('database_migrations', state['migrations']), '准备之后数据库迁移发生变化')
        require(self.docker.control(state['candidate'])['ready'], '候选当前不就绪')
        # 写入切换意图后再修改入口，进程中断时可显式 rollback 恢复两份备份。
        state['phase'] = 'switching'
        self.save(state)
        try:
            for path, before in state['nginx_before'].items():
                atomic_write(path, before.replace(state['old'] + ':8080', state['candidate'] + ':8080').encode('utf-8'))
            self.nginx_check()
            self.nginx_reload()
            self.wait_routes(state['candidate'])
        except Exception:
            # 任一域名验收失败均回切；候选可能已接到长请求，不能顺手停掉候选。
            self.restore(state)
            state['phase'] = 'rolled_back'
            self.save(state)
            raise
        state['phase'] = 'active-awaiting-retire'
        self.save(state)
        return state

    def retire(self):
        state = self.state()
        require(state['phase'] in ['active-awaiting-retire', 'retiring'], '当前阶段不能退役旧实例')
        self.verify_unchanged(state, switched=True)
        require(self.docker.control(state['candidate'])['ready'], '新实例不就绪，保留旧实例')
        self.verify_routes(state['candidate'])
        state['phase'] = 'retiring'
        self.save(state)
        old = self.docker.inspect(state['old'])
        if old['State']['Running']:
            deadline = self.clock() + self.cfg.get('drain_timeout_seconds', 3600)
            zeros = 0
            while zeros < 3:
                connections = self.docker.connections(state['old'])
                zeros = zeros + 1 if connections == 0 else 0
                # 控制接口不可用的首发旧版本仅用网络连接判断；新版再验证应用计数。
                if not state['legacy_old']:
                    status = self.docker.control(state['old'])
                else:
                    status = None
                if status and (status['active_requests'] or status['active_connections']):
                    zeros = 0
                require(self.clock() < deadline, '排空超时；入口已切换，旧容器保留运行，禁止强停')
                self.sleep(1)
            # 停止前再次验证流量仍去新实例，且旧容器未被替换。
            self.verify_unchanged(state, switched=True)
            self.verify_routes(state['candidate'])
            if not state['legacy_old']:
                status = self.docker.control(state['old'], 'drain')
                require(status['active_requests'] == 0 and status['active_connections'] == 0,
                    '旧实例仍有在途业务，保留运行')
            self.docker('stop', '--time', '3630', state['old'], timeout=3660)
        # 先停旧实例，后启用候选的主动任务，避免首发旧版本没有分布式锁而重复生成。
        promoted = self.docker.control(state['candidate'], 'promote')
        require(promoted['ready'] and promoted['background_enabled'], '旧实例已停止，新实例转正失败；请重试 retire')
        save_json(self.root / 'active.json', {'container': state['candidate'], 'image_id': state['image_id'],
            'source_hash': self.cfg['source_hash']})
        state['phase'] = 'retired'
        self.save(state)
        return state

    def rollback(self):
        state = self.state()
        require(state['phase'] in ['switching', 'active-awaiting-retire', 'retiring'], '当前阶段不允许快速回切')
        old = self.docker.inspect(state['old'])
        require(old['Id'] == state['old_id'] and old['State']['Running'], '旧实例已退役，不能直接重启旧代码回切')
        if not state['legacy_old']:
            status = self.docker.control(state['old'], 'resume')
            require(status['ready'], '旧实例不能恢复接单，保留当前入口')
        # 只允许本流程写入的前后两种配置，防止回滚覆盖其他人的变更。
        for path, before in state['nginx_before'].items():
            actual = Path(path).read_bytes().decode('utf-8')
            require(actual in [before, before.replace(state['old'] + ':8080', state['candidate'] + ':8080')], '代理配置存在外部修改')
        self.restore(state)
        state['phase'] = 'rolled_back'
        self.save(state)
        return state


@contextlib.contextmanager
def exclusive_lock(root):
    import fcntl
    root.mkdir(parents=True, exist_ok=True, mode=0o700)
    with (root / 'release.lock').open('a', encoding='utf-8') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--config', required=True, help='私有发布配置 JSON 路径')
    parser.add_argument('action', choices=['preflight', 'prepare', 'activate', 'retire', 'rollback'], nargs='?', default='preflight')
    args = parser.parse_args()
    release = Release(read_json(args.config))
    if args.action == 'preflight':
        state, _ = release.preflight()
        print('只读预检通过；当前服务：' + state['old'] + '；尚未启动或切换候选')
        return
    require(sys.platform == 'linux', '修改部署环境的动作只能在目标 Linux 主机显式运行')
    with exclusive_lock(release.root):
        state = getattr(release, args.action)()
    print('阶段：' + state['phase'] + '；候选：' + state['candidate'])


if __name__ == '__main__':
    sys.stdout.reconfigure(encoding='utf-8')
    sys.stderr.reconfigure(encoding='utf-8')
    try:
        main()
    except (ReleaseError, OSError, subprocess.TimeoutExpired) as exc:
        print('停止操作：' + str(exc), file=sys.stderr)
        sys.exit(1)
