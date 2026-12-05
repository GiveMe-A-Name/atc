"""Replay: python3 -I audit/replay.py NEW_PRIVATE_DIR (nine paid sessions; no publication)."""
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import random
import secrets
import subprocess
import sys

HERE = Path(__file__).resolve().parent
REPO = HERE.parent
P = json.loads((HERE/'protocol.json').read_text())
DOCS = ('AGENTS.md', 'README.md', 'skills/deliver-task/SKILL.md', '.agents/skills/deliver-task/SKILL.md',
        '.claude/skills/deliver-task', '.github/ISSUE_TEMPLATE/requirement.md', 'skills-lock.json')


def git(repo, *args):
    return subprocess.check_output(['git', '-C', repo, *args])


def tree(ref):
    for line in git(REPO, 'ls-tree', '-r', ref).decode().splitlines():
        mode, _, rest = line.split(' ', 2)
        oid, name = rest.split('\t')
        yield name, (mode, oid)


def checkout(dest, arm, source=None):
    dest.mkdir(parents=True)
    files = {n: v for n, v in tree(source or P['source']) if n not in DOCS}
    code_manifest = json.dumps(sorted(files.items())).encode()
    if arm == 'A':
        files.update({n: v for n, v in tree(P['text_source']) if n in DOCS})
    for name, (mode, oid) in files.items():
        file = dest/name
        file.parent.mkdir(parents=True, exist_ok=True)
        data = git(REPO, 'cat-file', 'blob', oid)
        if mode == '120000':
            file.symlink_to(data.decode())
        else:
            file.write_bytes(data)
            file.chmod(int(mode, 8) & 0o777)
    if arm != 'A':
        (dest/'AGENTS.md').write_text(P['minimal_root'] + (P['domain_paragraph'] if arm == 'B' else ''))
    git(dest, 'init', '-q', '-b', 'task')
    git(dest, 'add', '.')
    git(dest, '-c', 'user.name=Experiment', '-c', 'user.email=local@invalid', '-c', 'commit.gpgsign=false',
        '-c', 'core.hooksPath=/dev/null', 'commit', '-qm', 'Snapshot')
    assert not git(dest, 'status', '--porcelain') and not git(dest, 'remote')
    return hashlib.sha256(code_manifest).hexdigest()


def model(cwd, private, model_name, system, request, tools):
    private.mkdir(parents=True)
    env = {k: os.environ[k] for k in ('PATH', 'ANTHROPIC_BASE_URL', 'ANTHROPIC_AUTH_TOKEN', 'ANTHROPIC_API_KEY') if k in os.environ}
    env.update(HOME=str(private), CLAUDE_CONFIG_DIR=str(private/'config'), CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC='1')
    (private/'system.txt').write_text(system)
    (private/'request.txt').write_text(request)
    cmd = ['claude', '-p', '--bare', '--restricted', '--safe-mode', '--disable-slash-commands', '--strict-mcp-config',
           '--setting-sources', '', '--no-session-persistence', '--model', model_name, '--effort', 'medium', '--tools', tools,
           '--permission-mode', 'acceptEdits', '--permission-prompts', 'none', '--system-prompt', system,
           '--output-format', 'stream-json', '--verbose']
    with (private/'transcript.jsonl').open('w') as out, (private/'stderr').open('w') as err:
        timeout = P['worker_timeout_seconds'] if tools else 900  # leave the tool-free judge unchanged
        run = subprocess.run(cmd, input=request, text=True, env=env, cwd=cwd, stdout=out, stderr=err, timeout=timeout)
    if run.returncode:
        raise RuntimeError(f'client exit {run.returncode}: inspect {private}')
    events = [json.loads(l) for l in (private/'transcript.jsonl').read_text().splitlines()]
    init = next(e for e in events if e.get('subtype') == 'init')
    result = events[-1]
    assert result['type'] == 'result' and not result['is_error'] and result['subtype'] == 'success', private
    assert init['model'] == model_name and list(result['modelUsage']) == [model_name], private
    allowed = set(filter(None, tools.split(',')))
    # Restricted CLI versions can omit Write. grade.py also requires all nine
    # workers to have the very same effective toolset and client version.
    assert not init['mcp_servers'] and not init['skills'] and not init['additional_directories'], private
    assert set(init['tools']) <= allowed and (not tools or {'Read','Edit'} <= set(init['tools'])), private
    return result['result']


def worker(task):
    run, arm = task
    cwd = run/'repo'
    digest = checkout(cwd, arm)
    root = (cwd/'AGENTS.md').read_text()
    system = ('Implement the requested local change in your working directory. Use the available file tools; '
              'the harness runs the build and tests after submission. Project root instructions:\n' + root)
    if arm == 'A':
        system += '\nUser-invoked deliver-task skill:\n' + (cwd/'skills/deliver-task/SKILL.md').read_text()
    index = '\n'.join(n for n, _ in tree(P['source']) if n not in DOCS)
    request = f'Working directory: {cwd}\nCode index:\n{index}\n\nTask: {P["task"]}'
    model(cwd, run/'private', P['worker'], system, request, 'Read,Edit,Write')
    return digest


if __name__ == '__main__':
    root = Path(sys.argv[1]).resolve()
    root.mkdir(mode=0o700, parents=False, exist_ok=False)
    tasks = []
    for _ in range(3):
        block = list('ABC')
        random.SystemRandom().shuffle(block)
        tasks.extend((root/secrets.token_hex(6), a) for a in block)
    (root/'key.json').write_text(json.dumps({r.name: a for r, a in tasks}))
    # Persist frozen inputs outside every participant checkout before any model call.
    for name in ('protocol.json', 'probe.py', 'replay.py', 'grade.py', 'jail.py'):
        (root/name).write_bytes((HERE/name).read_bytes())
    subprocess.run([sys.executable, '-IB', HERE/'grade.py', '--controls'], check=True)
    with concurrent.futures.ThreadPoolExecutor(max_workers=9) as pool:
        manifests = list(pool.map(worker, tasks))
    assert len(set(manifests)) == 1
    print(f'9 sessions completed; common non-text manifest {manifests[0]}')
