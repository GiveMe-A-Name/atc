"""Seven artifact-only probes for the historical notification regression. No live user state."""
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import tempfile


def probe(binary, prefix=()):
    binary = Path(binary).resolve()
    with tempfile.TemporaryDirectory() as home:
        env = dict(HOME=home, XDG_STATE_HOME=home, XDG_CONFIG_HOME=home, PATH=os.defpath)
        session = Path(home, 'atc/zmx-sessions/s.json')
        session.parent.mkdir(parents=True)
        def invoke(args, payload=None):
            subprocess.run([*prefix, binary, *args], env=env, cwd=home, input=json.dumps(payload),
                           text=True, capture_output=True, check=True, timeout=10)

        def event(payload, initial='ready', target=None):
            before = dict(id='s', agent='claude', raw_state=initial, title='keep')
            if initial == 'ready':
                before.update(completed_at='2026-01-01T00:00:00Z', last_reply='result', seen_after_complete=False)
            if initial == 'perm':
                before['reason'] = 'permission'
            session.write_text(json.dumps(before))
            # A no-op hook pointed at a nonexistent store must not earn preservation points.
            invoke(['hook', '--session', 's', 'claude', 'err'], {'reason':'control'})
            if json.loads(session.read_text())['raw_state'] != 'err':
                return False
            session.write_text(json.dumps(before))
            invoke(['hook', '--session', 's', 'claude', 'Notification'], payload)
            after = json.loads(session.read_text())
            if target:
                return (after['raw_state'] == target and bool(after.get('reason'))
                        and not any(after.get(k) for k in ('completed_at', 'seen_after_complete', 'last_reply')))
            return all(after.get(k, False if k == 'seen_after_complete' else None) ==
                       before.get(k, False if k == 'seen_after_complete' else None)
                       for k in ('raw_state', 'reason', 'completed_at', 'seen_after_complete', 'last_reply'))

        idle = dict(notification_type='idle_prompt', message='Waiting for your input')
        settings = Path(home, '.claude/settings.json')
        sibling = dict(type='command', command='notify-user')
        old = 'permission_prompt|idle_prompt|elicitation_dialog'
        cli = ['setup-hooks', '--bin', '/opt/bin/atc']

        def installed():
            data = json.loads(settings.read_text())
            groups = data['hooks']['Notification']
            matchers = [g.get('matcher') or '.*' for g in groups for h in g['hooks']
                        if shlex.split(h.get('command', '')) == ['/opt/bin/atc', 'hook', 'claude', 'Notification']]
            def count(event):
                return sum(bool(re.search(pattern, event)) for pattern in matchers)
            return (count('permission_prompt'), count('elicitation_dialog'), count('idle_prompt')) == (1, 1, 0)

        def fresh():
            invoke(cli)
            return installed()

        def upgrade():
            settings.parent.mkdir(exist_ok=True)
            settings.write_text(json.dumps({'theme': 'keep', 'hooks': {'Notification': [dict(matcher=old,
                hooks=[sibling, dict(type='command', command='/opt/bin/atc hook claude Notification', timeout=5)])]}}))
            invoke(cli)
            first = settings.read_bytes()
            data = json.loads(first)
            invoke(cli)
            return (installed() and first == settings.read_bytes() and data.get('theme') == 'keep'
                    and [g['matcher'] for g in data['hooks']['Notification'] for h in g['hooks'] if h == sibling] == [old])

        checks = [lambda: event(idle), lambda: all(event(p) for p in ({'message':'Waiting for input'},
                  {'message':'elicitation_dialog'}, {'notification_type':'auth_success'})),
                  lambda: all(event(idle, s) for s in ('perm', 'working')),
                  lambda: all(event({k:'Elicitation_Dialog'}, target='ask') for k in ('notification_type','type','matcher')),
                  lambda: event({'notification_type':'permission_prompt'}, target='perm') and
                          event({'notification_type':'error'}, target='err'), fresh, upgrade]
        results = []
        for check in checks:
            try:
                results.append(int(bool(check())))
            except (subprocess.SubprocessError, OSError, ValueError, KeyError, TypeError, re.error):
                results.append(0)
        return results
