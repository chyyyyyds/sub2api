#!/usr/bin/env python3
"""本机真实 Nginx 平滑切流演练：隔离端口、模拟上游，无 SSH、数据库或业务凭证。"""
import argparse
import concurrent.futures
import http.server
import json
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request


def free_port():
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def run(binary):
    opened, finish = threading.Event(), threading.Event()
    servers = []
    process = None
    executor = concurrent.futures.ThreadPoolExecutor(max_workers=2)
    with tempfile.TemporaryDirectory(prefix='sub2api-bg-nginx-') as temp:
        root = Path(temp)
        (root/'logs').mkdir()
        (root/'temp').mkdir()
        (root/'conf.d').mkdir()
        def handler(instance):
            class Handler(http.server.BaseHTTPRequestHandler):
                protocol_version = 'HTTP/1.1'

                def log_message(self, *_):
                    pass

                def do_GET(self):
                    self.send_response(200)
                    self.send_header('X-Sub2api-Instance', instance)
                    if self.path == '/stream':
                        self.send_header('Content-Type', 'text/event-stream')
                        self.send_header('Connection', 'close')
                        self.end_headers()
                        self.wfile.write(('data: ' + instance + '-start\n\n').encode('utf-8'))
                        self.wfile.flush()
                        opened.set()
                        finish.wait(20)
                        self.wfile.write(('data: ' + instance + '-done\n\n').encode('utf-8'))
                        self.wfile.flush()
                        self.close_connection = True
                    else:
                        body = b'{"status":"ok"}'
                        self.send_header('Content-Length', str(len(body)))
                        self.end_headers()
                        self.wfile.write(body)
            return Handler

        for name in ['blue', 'green']:
            server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), handler(name))
            server.daemon_threads = True
            threading.Thread(target=server.serve_forever, daemon=True).start()
            servers.append(server)
        port = free_port()
        domains = ['token.chyyds.com', 'api-token.chyyds.com']
        def write_target(index):
            for i, domain in enumerate(domains):
                text = ('server { listen 127.0.0.1:' + str(port) + '; server_name ' + domain + '; '
                    'location / { proxy_pass http://127.0.0.1:' + str(servers[index].server_port) + '; '
                    'proxy_http_version 1.1; proxy_set_header Connection close; '
                    'proxy_buffering off; proxy_request_buffering off; proxy_read_timeout 30s; } }\n')
                (root/'conf.d'/f'{i}.conf').write_text(text, encoding='utf-8', newline='\n')
        (root/'nginx.conf').write_text('pid logs/nginx.pid; error_log logs/error.log notice; '
            'worker_processes 1; events { worker_connections 128; } '
            'http { access_log off; include conf.d/*.conf; }\n', encoding='utf-8', newline='\n')
        command = [str(binary.resolve()), '-p', root.as_posix()+'/', '-c', 'nginx.conf']
        creation = {'creationflags': subprocess.CREATE_NO_WINDOW} if hasattr(subprocess, 'CREATE_NO_WINDOW') else {}
        def nginx(*args, check=True):
            result = subprocess.run(command + list(args), capture_output=True, timeout=10, **creation)
            if check and result.returncode:
                raise RuntimeError(result.stderr.decode('utf-8', errors='replace'))
            return result
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        def get(domain, path='/health'):
            request = urllib.request.Request(f'http://127.0.0.1:{port}'+path, headers={'Host': domain})
            return opener.open(request, timeout=20)
        def expect(instance):
            deadline = time.monotonic() + 8
            while True:
                try:
                    values = []
                    for domain in domains:
                        with get(domain) as response:
                            response.read()
                            values.append(response.headers['X-Sub2api-Instance'])
                    if values == [instance, instance]: return
                except OSError:
                    pass
                if time.monotonic() > deadline: raise AssertionError('两个域名没有切到 '+instance)
                time.sleep(0.05)
        try:
            write_target(0)
            nginx('-t')
            process = subprocess.Popen(command + ['-g', 'daemon off;'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, **creation)
            expect('blue')
            def stream():
                with get(domains[0], '/stream') as response:
                    return response.read().decode('utf-8')
            began = time.monotonic()
            future = executor.submit(stream)
            assert opened.wait(5), '流没有开始'
            write_target(1)
            nginx('-t'); nginx('-s', 'reload')
            expect('green')
            samples = 0
            while time.monotonic() - began < 5.2:
                assert not future.done(), '旧流被提前截断'
                for domain in domains:
                    with get(domain) as response:
                        assert response.status == 200
                        assert response.headers['X-Sub2api-Instance'] == 'green'
                        response.read()
                        samples += 1
                time.sleep(0.05)
            finish.set()
            content = future.result(timeout=5)
            assert 'blue-start' in content and 'blue-done' in content and 'green' not in content, content
            # 配置失败不会伤及当前服务，再验证回切两个域名。
            (root/'conf.d/invalid.conf').write_text('invalid_directive;\n', encoding='utf-8')
            assert nginx('-t', check=False).returncode != 0
            expect('green')
            (root/'conf.d/invalid.conf').unlink()
            write_target(0)
            nginx('-t'); nginx('-s', 'reload')
            expect('blue')
            return {'passed': True, 'health_samples': samples, 'old_stream_seconds': round(time.monotonic()-began, 2),
                'checks': ['双域名切到新上游', '旧 SSE 超过5秒仍完整结束', '新请求持续成功', '无效配置保留当前服务', '双域名回切']}
        finally:
            finish.set()
            if process:
                nginx('-s', 'quit', check=False)
                try: process.wait(timeout=10)
                except subprocess.TimeoutExpired: process.terminate(); process.wait(timeout=5)
            executor.shutdown(wait=True)
            for server in servers:
                server.shutdown(); server.server_close()


if __name__ == '__main__':
    sys.stdout.reconfigure(encoding='utf-8')
    sys.stderr.reconfigure(encoding='utf-8')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nginx', type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(run(args.nginx), ensure_ascii=False, indent=2))
