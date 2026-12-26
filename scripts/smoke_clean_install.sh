#!/usr/bin/env bash
set -euo pipefail
umask 077
stage=archive
work=$(mktemp -d) || { echo 'FAIL mktemp'; exit 1; }
finish() {
    local status=$?
    trap - EXIT
    if ! rm -r -- "$work"; then status=1; stage=cleanup; fi
    if (( status )); then echo "FAIL clean install ($stage)" >&2
    else echo 'PASS clean install (archive, build, ping, admin login, Emby public info, login and Views)'; fi
    exit "$status"
}
trap finish EXIT
trap 'exit 130' INT TERM
cd "$(git rev-parse --show-toplevel)"
git archive HEAD | tar -xf - -C "$work"
(
cd "$work"
# Static initialization needs an index even for API-only tests.
if [[ ! -s public/dist/index.html ]]; then
    echo '<!doctype html><title>API smoke test</title>' > public/dist/index.html
fi
)
stage=build
(cd "$work" && go build -tags=jsoniter -o ./openlist .)
echo 'PASS archive and build'
stage='server or API checks'
cd "$work"
python3 - <<'PY'
import http.client, json, os, re, secrets, signal, socket, subprocess, sys, time
from pathlib import Path


def stop(*_):
    raise SystemExit(130)


def request(path, body=None, headers=None):
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=3)
    try:
        conn.request('GET' if body is None else 'POST', path,
                     None if body is None else json.dumps(body),
                     {'Content-Type': 'application/json', **(headers or {})})
        response = conn.getresponse()
        if response.status != 200:
            raise SystemExit(f'FAIL {path} HTTP {response.status}')
        raw = response.read()
        return raw if path == '/ping' else json.loads(raw)
    finally:
        conn.close()


def api(path, body=None, headers=None):
    result = request(path, body, headers)
    if result.get('code') != 200:
        raise SystemExit(f'FAIL {path} API response')
    return result.get('data')


def check(server):
    for _ in range(120):
        if server.poll() is not None:
            raise SystemExit('FAIL server exited before readiness')
        try:
            if request('/ping') == b'pong':
                break
        except OSError:
            pass
        time.sleep(0.25)
    else:
        raise SystemExit('FAIL /ping timeout')
    print('PASS /ping')
    match = re.search(r'initial password is: (\S+)', Path('startup.log').read_text(errors='replace'))
    if not match:
        raise SystemExit('FAIL missing bootstrap password')
    if server.poll() is not None or match.group(1) != initial_password:
        raise SystemExit('FAIL bootstrap identity')
    password = match.group(1)
    login = api('/api/auth/login', {'username': 'admin', 'password': password})
    auth = {'Authorization': login['token']}
    if not auth['Authorization']:
        raise SystemExit('FAIL empty admin token')
    print('PASS admin login')
    settings = []
    for key in ('media_enabled', 'media_emby_enabled'):
        item = api('/api/admin/setting/get?key=' + key, headers=auth)
        item['value'] = 'true'
        settings.append(item)
    api('/api/admin/setting/save', settings, auth)
    info = request('/@emby/System/Info/Public')
    if not info.get('Id') or not info.get('Version'):
        raise SystemExit('FAIL Emby public info')
    print('PASS Emby public info')
    result = request('/@emby/Users/AuthenticateByName', {'Username': 'admin', 'Pw': password},
                     {'X-Emby-Authorization': 'MediaBrowser Client="Smoke", Device="Local", DeviceId="smoke", Version="1"'})
    uid = result['User']['Id']
    token = result['AccessToken']
    if not uid or not token:
        raise SystemExit('FAIL Emby login')
    views = request(f'/@emby/Users/{uid}/Views', headers={'X-Emby-Token': token})
    # No libraries are enabled yet. Go can serialize the nil slice as null.
    if views.get('TotalRecordCount') != 0 or views.get('Items', False) not in (None, []):
        raise SystemExit('FAIL Emby Views')
    print('PASS Emby login and Views')


try:
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
except OSError as exc:
    sys.exit(f'FAIL localhost socket unavailable ({exc.strerror})')
Path('data').mkdir()
Path('data/config.json').write_text(json.dumps({'scheme': {'address': '127.0.0.1', 'http_port': port}}))
signal.signal(signal.SIGTERM, stop)
initial_password = secrets.token_hex(20)
env = {'OPENLIST_ADMIN_PASSWORD': initial_password, 'HOME': os.getcwd(), 'PATH': os.environ['PATH']}
with open('startup.log', 'wb') as log:
    server = subprocess.Popen(['./openlist', 'server', '--data', './data'], stdout=log,
                              stderr=subprocess.STDOUT, env=env)
    try:
        check(server)
    except Exception as exc:
        sys.exit('FAIL unexpected server response or connection error (' + type(exc).__name__ + ')')
    finally:
        server.terminate()
        try:
            server.wait(timeout=10)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()
PY
