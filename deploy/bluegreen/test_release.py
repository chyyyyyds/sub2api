"""纯本地故障注入测试，不使用 SSH、Docker daemon 或线上凭证。"""
import copy
import http.server
import importlib.util
import json
from pathlib import Path
import tempfile
import threading
import unittest

spec = importlib.util.spec_from_file_location('bluegreen_release', Path(__file__).with_name('release.py'))
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class Clock:
    now = 0

    def sleep(self, seconds):
        self.now += seconds


class FakeDocker:
    def __init__(self, cfg, migrations):
        self.cfg, self.schema = cfg, migrations
        self.calls, self.stops = [], []
        self.containers = {'sub2api-b2b-app': {'Id': 'old-id', 'Name': '/sub2api-b2b-app',
            'Image': 'old-image', 'State': {'Running': True},
            'HostConfig': {'PortBindings': {'8080/tcp': [{'HostPort': '18084'}]}}}}
        self.labels = {'com.chyyds.release.source': 'local-workspace',
            'com.chyyds.release.snapshot': cfg['source_hash'], 'org.opencontainers.image.version': '6.6.6'}
        self.capability = 'blue-green-v1'
        self.ready, self.promoted = True, False
        self.promoted_names, self.draining, self.failed_controls = set(), set(), set()
        self.busy = {}
        self.image_id = 'new-image'
        self.image_migrations = None
        self.remaining = [0]
        self.old_active = 0
        self.bad_route = False
        self.fail_config_test = False
        self.base = {'services': {'b2b-app': {'environment': {'JWT_SECRET': 'test-only-jwt',
            'TOTP_ENCRYPTION_KEY': 'test-only-totp'}, 'volumes': [{'type': 'bind', 'source': '/private/data', 'target': '/app/data'}],
            'networks': {'private': None, 'proxy': {'aliases': ['sub2api-b2b-app']}}, 'depends_on': {'postgres': {}},
            'ports': ['127.0.0.1:18084:8080'], 'restart': 'unless-stopped'}},
            'networks': {'private': {'name': 'sub2api-b2b_private'}, 'proxy': {'name': 'chyyds-proxy'}}}

    def inspect(self, name):
        return copy.deepcopy(self.containers[name])

    def control(self, name, action='status'):
        self.calls.append(('control', name, action))
        if name == 'sub2api-b2b-app':
            raise release.ReleaseError('旧版没有控制接口')
        if name in self.failed_controls:
            raise release.ReleaseError('控制接口故障')
        if action == 'promote':
            self.promoted = True
            self.promoted_names.add(name)
        if action == 'drain':
            self.draining.add(name)
        if action == 'resume':
            self.draining.discard(name)
        return {'ready': self.ready and name not in self.draining, 'background_enabled': name in self.promoted_names,
            'active_requests': self.busy.get(name, 0), 'active_connections': 0}

    def connections(self, name):
        if len(self.remaining) > 1:
            return self.remaining.pop(0)
        return self.remaining[0]

    def __call__(self, *args, **kwargs):
        args = tuple(str(arg) for arg in args)
        self.calls.append(args)
        if args[:2] == ('image', 'inspect'):
            return json.dumps([{'Id': self.image_id, 'Config': {'Labels': self.labels}}])
        if args[0] == 'run':
            return json.dumps({'version': '6.6.6', 'capability': self.capability,
                'migrations': self.schema if self.image_migrations is None else self.image_migrations})
        if args[:2] == ('exec', self.cfg['postgres_container']):
            return json.dumps(self.schema)
        if args[0] == 'compose' and 'config' in args:
            return json.dumps(self.base)
        if args[0] == 'compose' and 'up' in args:
            candidate = release.read_json(args[args.index('-f')+1])['services']['candidate']
            name = candidate['container_name']
            self.containers[name] = {'Id': 'id-' + name, 'Name': '/' + name, 'Image': candidate['image'],
                'State': {'Running': True}, 'HostConfig': {'PortBindings': {'8080/tcp': [{'HostPort': candidate['ports'][0]['published']}]}}}
            return ''
        if args[:2] == ('exec', self.cfg['nginx_container']):
            if args[-1] == '-t' and self.fail_config_test:
                self.fail_config_test = False
                raise release.ReleaseError('注入 Nginx 配置校验失败')
            if 'wget -S' in args[-1]:
                text = Path(self.cfg['nginx_config_paths'][0]).read_text(encoding='utf-8')
                match = release.re.search(r'set \$\w+ ([^;\s]+):8080;', text)
                name = match.group(1) if match else ''
                if self.bad_route and 'api-token.chyyds.com' in args[-1]:
                    name = 'wrong-instance'
                return '  X-Sub2api-Instance: ' + name + '\n'
            return ''
        if args[0] == 'stop':
            self.stops.append(args[-1])
            self.containers[args[-1]]['State']['Running'] = False
            return ''
        raise AssertionError(args)


class ReleaseTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.compose = self.root/'compose.yaml'
        self.compose.write_text('服务配置\n', encoding='utf-8')
        paths = []
        for domain in ['token.chyyds.com', 'api-token.chyyds.com']:
            path = self.root/(domain+'.conf')
            path.write_text('server_name ' + domain + ';\nset $upstream sub2api-b2b-app:8080;\n', encoding='utf-8')
            paths.append(str(path))
        smoke = self.root/'smoke.private.json'
        smoke.write_text('{}', encoding='utf-8')
        self.cfg = {'source_hash': 'a'*64, 'image': 'workspace-image', 'state_dir': str(self.root/'state'),
            'compose_path': str(self.compose), 'project': 'sub2api-b2b', 'service': 'b2b-app',
            'initial_container': 'sub2api-b2b-app', 'postgres_container': 'postgres', 'nginx_container': 'nginx',
            'nginx_config_paths': paths, 'slot_ports': [18084, 18085], 'smoke_request_path': str(smoke),
            'startup_timeout_seconds': 3, 'drain_timeout_seconds': 5}
        self.docker = FakeDocker(self.cfg, {'001.sql': 'checksum'})
        self.clock, self.smokes = Clock(), []
        self.rel = release.Release(self.cfg, self.docker, self.clock.sleep, lambda: self.clock.now,
            lambda port, spec, stream: self.smokes.append((port, stream)))
        self.before = {p: Path(p).read_bytes() for p in paths}

    def test_preflight_is_read_only(self):
        self.rel.preflight()
        self.assertFalse(self.rel.root.exists())
        self.assertFalse(self.docker.stops)
        self.assertFalse(any(c[0] == 'compose' and 'up' in c for c in self.docker.calls))

    def test_known_line_ending_difference_is_blocked_by_default(self):
        name = '248_koko_video_tasks.sql'
        old, current = release.KNOWN_LINE_ENDING_CHECKSUMS[name]
        self.docker.schema = {name: old}
        self.docker.image_migrations = {name: current}
        with self.assertRaisesRegex(release.ReleaseError, '迁移摘要不同'):
            self.rel.prepare()
        self.assertFalse(any(call[0] == 'compose' and 'up' in call for call in self.docker.calls))

    def test_reviewed_line_ending_difference_preserves_database_record(self):
        name = '248_koko_video_tasks.sql'
        old, current = release.KNOWN_LINE_ENDING_CHECKSUMS[name]
        self.cfg['reviewed_line_ending_checksums'] = [name]
        self.docker.schema = {name: old}
        self.docker.image_migrations = {name: current}
        state = self.rel.prepare()
        self.assertEqual(state['database_migrations'], {name: old})
        self.assertEqual(state['line_ending_compatibility'], [name])
        self.rel.activate()
        self.assertEqual(self.docker.schema, {name: old})

    def test_reviewed_line_ending_does_not_allow_unknown_checksum(self):
        name = '248_koko_video_tasks.sql'
        old, current = release.KNOWN_LINE_ENDING_CHECKSUMS[name]
        self.cfg['reviewed_line_ending_checksums'] = [name]
        for actual, expected in [('unexpected', current), (old, 'unexpected')]:
            self.docker.schema = {name: actual}
            self.docker.image_migrations = {name: expected}
            with self.assertRaisesRegex(release.ReleaseError, '迁移摘要不同'):
                self.rel.preflight()

    def test_reviewed_line_ending_detects_database_change_after_prepare(self):
        name = '248_koko_video_tasks.sql'
        old, current = release.KNOWN_LINE_ENDING_CHECKSUMS[name]
        self.cfg['reviewed_line_ending_checksums'] = [name]
        self.docker.schema = {name: old}
        self.docker.image_migrations = {name: current}
        self.rel.prepare()
        self.docker.schema = {name: current}
        with self.assertRaisesRegex(release.ReleaseError, '准备之后数据库迁移发生变化'):
            self.rel.activate()
        self.assertEqual(self.before, {path: Path(path).read_bytes() for path in self.before})

    def test_reviewed_line_ending_rejects_unknown_migration_name(self):
        self.cfg['reviewed_line_ending_checksums'] = ['another.sql']
        with self.assertRaisesRegex(release.ReleaseError, '未知迁移'):
            self.rel.preflight()

    def test_candidate_is_isolated_and_has_stop_grace(self):
        state = self.rel.prepare()
        service = release.read_json(self.rel.run_dir/'candidate.json')['services']['candidate']
        self.assertEqual(state['port'], 18085)
        self.assertEqual(service['stop_grace_period'], '3630s')
        self.assertEqual(service['environment']['SERVER_DEPLOYMENT_STANDBY'], 'true')
        self.assertNotIn('aliases', service['networks']['proxy'])
        self.assertNotIn('depends_on', service)
        self.assertEqual(self.smokes, [(18085, False), (18085, True)])
        self.assertEqual(self.before, {p: Path(p).read_bytes() for p in self.before})
        self.assertEqual(self.compose.read_text(encoding='utf-8'), '服务配置\n')

    def test_success_does_not_stop_old_before_explicit_retire(self):
        state = self.rel.prepare()
        self.rel.activate()
        self.assertFalse(self.docker.stops)
        self.assertFalse(self.docker.promoted)
        self.docker.remaining = [2, 1, 0, 0, 0]
        state = self.rel.retire()
        self.assertEqual(state['phase'], 'retired')
        self.assertEqual(self.docker.stops, ['sub2api-b2b-app'])
        stop_index = next(i for i, c in enumerate(self.docker.calls) if c[0] == 'stop')
        promote_index = self.docker.calls.index(('control', state['candidate'], 'promote'))
        self.assertLess(stop_index, promote_index)
        self.assertEqual(release.read_json(self.rel.root/'active.json')['container'], state['candidate'])

    def test_drain_timeout_keeps_old_running(self):
        self.rel.prepare(); self.rel.activate()
        self.docker.remaining = [1]
        with self.assertRaisesRegex(release.ReleaseError, '排空超时'):
            self.rel.retire()
        self.assertFalse(self.docker.stops)
        self.assertFalse(self.docker.promoted)
        self.assertEqual(self.rel.state()['phase'], 'retiring')

    def test_proxy_validation_failure_restores_both_files(self):
        self.rel.prepare()
        self.docker.fail_config_test = True
        with self.assertRaises(release.ReleaseError):
            self.rel.activate()
        self.assertEqual(self.before, {p: Path(p).read_bytes() for p in self.before})
        self.assertFalse(self.docker.stops)

    def test_actual_direct_domain_mismatch_rolls_back(self):
        self.rel.prepare()
        self.docker.bad_route = True
        with self.assertRaisesRegex(release.ReleaseError, '实际入口'):
            self.rel.activate()
        self.assertEqual(self.rel.state()['phase'], 'rolled_back')
        self.assertEqual(self.before, {p: Path(p).read_bytes() for p in self.before})
        self.assertFalse(self.docker.stops)

    def test_rollback_preserves_candidate_inflight_requests(self):
        self.rel.prepare(); self.rel.activate(); self.rel.rollback()
        self.assertEqual(self.before, {p: Path(p).read_bytes() for p in self.before})
        self.assertFalse(self.docker.stops)

    def test_retired_legacy_cannot_be_restarted_for_rollback(self):
        self.rel.prepare(); self.rel.activate(); self.rel.retire()
        with self.assertRaises(release.ReleaseError):
            self.rel.rollback()

    def test_replaced_old_container_blocks_switch(self):
        self.rel.prepare()
        self.docker.containers['sub2api-b2b-app']['Id'] = 'changed-id'
        with self.assertRaisesRegex(release.ReleaseError, '旧容器'):
            self.rel.activate()

    def test_external_proxy_edits_are_not_overwritten(self):
        self.rel.prepare()
        Path(self.cfg['nginx_config_paths'][0]).write_text('其他人的修改', encoding='utf-8')
        with self.assertRaisesRegex(release.ReleaseError, '其他操作修改'):
            self.rel.activate()

    def test_source_mismatch_blocks_before_startup(self):
        self.docker.labels['com.chyyds.release.snapshot'] = 'b'*64
        with self.assertRaisesRegex(release.ReleaseError, '冻结源码不一致'):
            self.rel.prepare()
        self.assertFalse(self.rel.root.exists())

    def test_missing_capability_blocks_legacy_image(self):
        self.docker.capability = 'legacy'
        with self.assertRaisesRegex(release.ReleaseError, '缺少蓝绿修复'):
            self.rel.prepare()

    def test_migration_difference_blocks_before_app_start(self):
        original = self.rel.migrations
        self.rel.migrations = lambda: {'001.sql': 'changed', '002.sql': 'pending'}
        with self.assertRaisesRegex(release.ReleaseError, '兼容迁移'):
            self.rel.prepare()
        self.assertFalse(self.rel.root.exists())
        self.rel.migrations = original

    def test_prepare_failure_never_changes_traffic(self):
        self.docker.ready = False
        with self.assertRaisesRegex(release.ReleaseError, '候选启动超时'):
            self.rel.prepare()
        self.assertEqual(self.before, {p: Path(p).read_bytes() for p in self.before})
        self.assertFalse(self.docker.stops)

    def test_failed_business_smoke_blocks_activation(self):
        def fail(*_): raise release.ReleaseError('业务验收失败')
        self.rel.smoke = fail
        with self.assertRaisesRegex(release.ReleaseError, '业务验收失败'):
            self.rel.prepare()
        with self.assertRaisesRegex(release.ReleaseError, '尚未完成验收'):
            self.rel.activate()
        self.assertFalse(self.docker.stops)

    def test_transient_smoke_failure_can_retry_same_candidate(self):
        original = self.rel.smoke
        def fail(*_): raise release.ReleaseError('短暂验收故障')
        self.rel.smoke = fail
        with self.assertRaises(release.ReleaseError):
            self.rel.prepare()
        self.rel.smoke = original
        self.assertEqual(self.rel.prepare()['phase'], 'ready')
        self.assertFalse(self.docker.stops)

    def test_unique_release_id_allows_reusing_previous_source(self):
        second = dict(self.cfg, release_id='rollback-20261130-1')
        rel = release.Release(second, self.docker, self.clock.sleep, lambda: self.clock.now, self.rel.smoke)
        state = rel.prepare()
        self.assertEqual(state['candidate'], 'sub2api-b2b-bg-rollback-20261130-1')
        self.assertNotEqual(rel.run_dir, self.rel.run_dir)

    def test_changed_source_cannot_reuse_state(self):
        self.cfg['release_id'] = 'same-release'
        self.rel = release.Release(self.cfg, self.docker, self.clock.sleep, lambda: self.clock.now, self.rel.smoke)
        self.rel.prepare()
        self.cfg['source_hash'] = 'b'*64
        with self.assertRaisesRegex(release.ReleaseError, '源码摘要与已有状态不一致'):
            self.rel.activate()

    def next_release(self):
        self.rel.prepare(); self.rel.activate()
        first = self.rel.retire()
        cfg = dict(self.cfg, source_hash='b'*64, release_id='second-release')
        self.docker.labels['com.chyyds.release.snapshot'] = cfg['source_hash']
        self.docker.image_id = 'second-image'
        rel = release.Release(cfg, self.docker, self.clock.sleep, lambda: self.clock.now, self.rel.smoke)
        return first, rel

    def test_second_release_uses_active_record_and_alternates_port(self):
        first, rel = self.next_release()
        second = rel.prepare()
        self.assertEqual(second['old'], first['candidate'])
        self.assertEqual(second['port'], 18084)
        self.assertFalse(second['legacy_old'])
        rel.activate(); rel.retire()
        self.assertEqual(self.docker.stops, ['sub2api-b2b-app', first['candidate']])

    def test_new_old_instance_with_busy_handler_is_not_stopped(self):
        first, rel = self.next_release()
        rel.prepare(); rel.activate()
        self.docker.busy[first['candidate']] = 1
        with self.assertRaisesRegex(release.ReleaseError, '排空超时'):
            rel.retire()
        self.assertNotIn(first['candidate'], self.docker.stops)

    def test_new_control_failure_is_not_treated_as_legacy(self):
        first, rel = self.next_release()
        rel.prepare(); rel.activate()
        self.docker.failed_controls.add(first['candidate'])
        with self.assertRaisesRegex(release.ReleaseError, '控制接口故障'):
            rel.retire()
        self.assertNotIn(first['candidate'], self.docker.stops)

    def test_rollback_resumes_new_old_instance_before_routing(self):
        first, rel = self.next_release()
        rel.prepare(); rel.activate()
        self.docker.draining.add(first['candidate'])
        rel.rollback()
        self.assertNotIn(first['candidate'], self.docker.draining)
        self.assertNotIn(first['candidate'], self.docker.stops)

    def test_toc_single_mixed_nginx_config_release(self):
        mixed_conf = self.root / 'weekly-meal.conf'
        mixed_conf.write_text(
            'server {\n'
            '  server_name chyyds.com www.chyyds.com;\n'
            '  set $legacy_payment_upstream new-api:3000;\n'
            '  set $sub2api_v11_upstream sub2api-v11-prod-app:8080;\n'
            '}\n',
            encoding='utf-8',
        )
        toc_cfg = dict(self.cfg)
        toc_cfg.update(
            project='sub2api-v11-prod',
            service='sub2api',
            initial_container='sub2api-v11-prod-app',
            nginx_config_paths=[str(mixed_conf)],
            verify_domains=['chyyds.com'],
            slot_ports=[18083, 18086],
            candidate_prefix='sub2api-v11-prod-bg-',
            compose_project_prefix='toc-bg-',
            state_dir=str(self.root / 'toc-state'),
            release_id='20261208-toc-1',
        )
        toc_docker = FakeDocker(toc_cfg, {'001.sql': 'checksum'})
        toc_docker.containers = {
            'sub2api-v11-prod-app': {
                'Id': 'toc-old-id', 'Name': '/sub2api-v11-prod-app',
                'State': {'Running': True}, 'Config': {'Env': []},
                'HostConfig': {'PortBindings': {'8080/tcp': [{'HostPort': '18083'}]}},
            }
        }
        toc_docker.base = {
            'services': {'sub2api': {
                'environment': {'JWT_SECRET': 'test-jwt', 'TOTP_ENCRYPTION_KEY': 'test-totp'},
                'networks': {'private': None, 'proxy': {'aliases': ['sub2api-v11-prod-app']}},
                'ports': ['127.0.0.1:18083:8080'], 'restart': 'unless-stopped',
            }},
            'networks': {'private': {'name': 'sub2api-v11-prod_private'}, 'proxy': {'name': 'chyyds-proxy'}},
        }
        toc_rel = release.Release(toc_cfg, toc_docker, self.clock.sleep, lambda: self.clock.now,
            lambda port, spec, stream: self.smokes.append((port, stream)))
        state = toc_rel.prepare()
        self.assertEqual(state['candidate'], 'sub2api-v11-prod-bg-20261208-toc-1')
        self.assertEqual(state['port'], 18086)
        toc_rel.activate()
        updated = mixed_conf.read_text(encoding='utf-8')
        # 仅替换 ToC 业务 upstream，同文件其他服务 upstream 原样保留。
        self.assertIn('set $legacy_payment_upstream new-api:3000;', updated)
        self.assertIn('set $sub2api_v11_upstream sub2api-v11-prod-bg-20261208-toc-1:8080;', updated)


class SmokeTest(unittest.TestCase):
    def setUp(self):
        self.response = b''
        self.content_type = 'text/event-stream'
        case = self
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def do_POST(self):
                self.rfile.read(int(self.headers.get('Content-Length', 0)))
                self.send_response(200)
                self.send_header('Content-Type', case.content_type)
                self.send_header('Content-Length', str(len(case.response)))
                self.end_headers()
                self.wfile.write(case.response)
        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.request = {'path': '/v1/messages', 'headers': {}, 'body': {'model': 'local-fixture'},
            'expected_text': 'OK', 'stream_end_markers': ['event: message_stop']}

    def test_split_stream_tokens_are_joined(self):
        self.response = (b'data: {"delta":{"text":"O"}}\n\n'
            b'data: {"delta":{"text":"K"}}\n\nevent: message_stop\ndata: {"type":"message_stop"}\n\n')
        release.smoke_request(self.server.server_port, self.request, True)

    def test_partial_stream_is_rejected(self):
        self.response = b'data: {"delta":{"text":"OK"}}\n\n'
        with self.assertRaisesRegex(release.ReleaseError, '未正常结束'):
            release.smoke_request(self.server.server_port, self.request, True)

    def test_stream_error_is_rejected_even_with_end_marker(self):
        self.response = b'data: {"error":{"message":"bad"}}\n\nevent: message_stop\n\n'
        with self.assertRaisesRegex(release.ReleaseError, '包含错误'):
            release.smoke_request(self.server.server_port, self.request, True)

    def test_regular_message_is_decoded(self):
        self.content_type = 'application/json'
        self.response = b'{"content":[{"type":"text","text":"OK"}]}'
        release.smoke_request(self.server.server_port, self.request, False)

    def test_json_error_is_rejected(self):
        self.content_type = 'application/json'
        self.response = b'{"error":{"message":"OK is unavailable"}}'
        with self.assertRaisesRegex(release.ReleaseError, '包含错误'):
            release.smoke_request(self.server.server_port, self.request, False)


if __name__ == '__main__':
    unittest.main(verbosity=2)
