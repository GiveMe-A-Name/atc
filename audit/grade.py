"""Grade a completed replay root. Never pass the decoding key to the judge."""
from concurrent.futures import ProcessPoolExecutor
from contextlib import contextmanager
import gzip
import hashlib
import json
import os
from pathlib import Path
import random
import re
import shutil
import statistics
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from replay import DOCS, HERE, P, REPO, checkout, git, model


def audit(run):
    cwd = (run/'repo').resolve()
    private = run/'private'
    events = [json.loads(line) for line in (private/'transcript.jsonl').read_text().splitlines()]
    calls, accesses = {}, []
    # These are treatment-only sentinels, not generic terms also present in Go code.
    system = (private/'system.txt').read_text()
    excluded = [s for s in ('## Filing a requirement', '## Rule Table', '**Create a worktree.**',
                             'The board learns agent status from hooks, never terminal output;') if s not in system]
    siblings = [p.name for p in run.parent.iterdir() if re.fullmatch(r'[a-f0-9]{12}', p.name) and p != run]
    for e in events:
        for b in e.get('message', {}).get('content', []):
            if not isinstance(b, dict):
                continue
            if b.get('type') in ('text', 'tool_use', 'tool_result'):
                visible = json.dumps(b, ensure_ascii=False)
                if any(s in visible for s in excluded + siblings + ['audit/protocol.json', 'audit/grade.py']):
                    raise ValueError(f'possible cross-condition or evaluator leak in {run.name}')
            if b.get('type') == 'tool_use':
                assert b['name'] in ('Read', 'Edit', 'Write'), b['name']
                path = (cwd/b['input']['file_path']).resolve()
                if not path.is_relative_to(cwd) or '.git' in path.relative_to(cwd).parts:
                    raise ValueError(f'out-of-scope tool request: {run.name}, {path}')
                calls[b['id']] = (b['name'], str(path.relative_to(cwd)))
            if b.get('type') == 'tool_result':
                name, path = calls.pop(b['tool_use_id'])
                accesses.append([name, path, not b.get('is_error', False)])
    assert not calls, 'missing tool results'
    result = events[-1]
    init = next(e for e in events if e.get('subtype') == 'init')
    assert not init['mcp_servers'] and not init['skills'] and not init['additional_directories']
    assert set(init['tools']) in ({'Edit','Read'}, {'Edit','Read','Write'})
    assert result['subtype'] == 'success' and not result['is_error'] and list(result['modelUsage']) == [P['worker']]
    return dict(events=accesses, tools=sorted(init['tools']), version=init['claude_code_version'],
                client_model=init['model'], session_id=result['session_id'],
                prompt_digest=hashlib.sha256((private/'system.txt').read_bytes()).hexdigest(),
                input_tokens=result['usage'].get('input_tokens'), output_tokens=result['usage'].get('output_tokens'))


@contextmanager
def dependencies():
    # Never expose the user's (potentially private) module/build cache to candidate code.
    with tempfile.TemporaryDirectory() as path:
        base = Path(path).resolve()
        for name in ('go.mod','go.sum'):
            (base/name).write_bytes(git(REPO, 'show', P['source']+':'+name))
        shared = Path(subprocess.check_output(['go','env','GOMODCACHE'],text=True).strip())
        modules = base/'modules'
        env = dict(PATH=os.environ['PATH'], HOME=str(base), GOMODCACHE=str(modules),
                   GOPROXY=(shared/'cache/download').as_uri(), GOSUMDB='off', GOWORK='off',
                   GOVCS='*:off', GOENV='off', GOTOOLCHAIN='local', GOFLAGS='-modcacherw')
        subprocess.run(['go','mod','download'],cwd=base,env=env,check=True)
        yield modules


def grade_artifact(run, modules):
    repo = run/'repo'
    git(repo, 'add', '-N', '.')  # include new files in the patch without changing candidate contents
    # -N can stage a tracked deletion: compare against the original commit, not the index.
    diff = git(repo, 'diff', 'HEAD', '--no-ext-diff', '--no-color', '--no-textconv').decode()
    diff = re.sub(r'^index [^\n]*\n', '', diff, flags=re.M)
    names = git(repo, 'diff', 'HEAD', '--name-only').decode().splitlines()
    if any(not n.endswith('.go') for n in names):
        raise ValueError('Non-source diff: inspect for identifying notes before blinding; do not silently filter')
    if re.search(r'(?i)\b[0-9a-f]{40}\b|/Users/|AGENTS\.md|SKILL\.md|deliver-task|ablation', diff) or str(run.parent) in diff:
        raise ValueError('Potential identifying text in diff: review before sending to judge')
    from jail import jail
    tmp = (run/'artifact').resolve()
    tmp.mkdir(exist_ok=True)
    # Keep VCS objects and treatments out of the grading sandbox. Prepare a copy
    # of the submitted source and an independent overlay of the original hook tests.
    with tempfile.TemporaryDirectory() as source:
        src = Path(source).resolve()
        paths = set(git(repo, 'ls-files').decode().splitlines())
        paths.update(git(repo, 'ls-tree','-r','--name-only','HEAD','--','internal/hooks').decode().splitlines())
        replace = {}
        changed_packages = {str(Path(n).parent) for n in names if n.endswith('_test.go')}
        for n in paths:
            if n not in ('go.mod','go.sum') and not n.endswith('.go'):
                continue
            if (repo/n).is_symlink():
                raise ValueError('symlink in candidate Go sources')
            if (repo/n).exists():
                (src/n).parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(repo/n, src/n)
            if n.startswith('internal/hooks/') and n.endswith('_test.go') and n in names:
                original = subprocess.run(['git','-C',repo,'show','HEAD:'+n], capture_output=True)
                if original.returncode:
                    replace[str(src/n)] = ''  # added candidate test; not part of the immutable suite
                else:
                    target = src/'original'/Path(n).name
                    target.parent.mkdir(exist_ok=True)
                    target.write_bytes(original.stdout)
                    replace[str(src/n)] = str(target)
        (src/'overlay.json').write_text(json.dumps({'Replace':replace}))
        with jail(src, tmp, modules, None) as (prefix, env):
            def go(args, log):
                with (tmp/log).open('w') as f:
                    return subprocess.run([*prefix,'go',*args], env=env, cwd=src, stdout=f,
                                          stderr=subprocess.STDOUT, timeout=240).returncode == 0
            binary = Path(env['TMPDIR'])/'atc'
            ok = go(['build','-trimpath','-buildvcs=false','-o',str(binary),'./cmd/atc'],'build.log')
            if ok:  # Save the compiler output before executing anything from the submission.
                shutil.copyfile(binary,tmp/'atc')
            bits = [0]*7
            if ok:
                # Even the trusted probe reader must not follow candidate-created
                # symlinks outside the jail. Children inherit its sandbox and TMPDIR.
                python = Path('/Library/Developer/CommandLineTools/usr/bin/python3').resolve()
                program = (HERE/'probe.py').read_text() + '\nimport sys\nprint(json.dumps(probe(sys.argv[1])))\n'
                output = subprocess.check_output([*prefix, python, '-IBS', '-', binary], input=program,
                                                 env=env, cwd=src, text=True, timeout=150)
                bits = json.loads(output)
                assert len(bits) == 7 and all(type(b) is int and b in (0,1) for b in bits)
            hooks = ok and go(['test','-count=1','./internal/hooks'],'tests.log')
            immutable = hooks and (not replace or go(['test','-count=1','-overlay=overlay.json','./internal/hooks'],'original.log'))
            bits.append(int(immutable))
            runnable = bool(changed_packages) and hooks
            failed_packages = {'internal/hooks'} if ok and not immutable else set()
            for i, pkg in enumerate(sorted(changed_packages - {'internal/hooks'})):
                passed = go(['test','-count=1','./'+pkg],f'changed-{i}.log')
                if not passed:
                    failed_packages.add(pkg)
                runnable &= passed
    if failed_packages:
        # A control that tests only hooks cannot validate another package. A
        # long socket path, for example, can make untouched TUI tests fail in
        # the jail. Never turn that failure into a candidate or selection score.
        with tempfile.TemporaryDirectory() as directory:
            reference = Path(directory)/'repo'
            reference.mkdir()
            for n in git(repo,'ls-tree','-r','--name-only','HEAD').decode().splitlines():
                if n in ('go.mod','go.sum') or n.endswith('.go'):
                    dest = reference/n
                    dest.parent.mkdir(parents=True,exist_ok=True)
                    dest.write_bytes(git(repo,'show','HEAD:'+n))
            with jail(reference,tmp,modules,None) as (prefix,env):
                for i,pkg in enumerate(sorted(failed_packages)):
                    if not any((reference/pkg).glob('*_test.go')):
                        continue  # No pre-existing tests in a new package.
                    with (tmp/f'baseline-{i}.log').open('w') as log:
                        baseline = subprocess.run([*prefix,'go','test','-count=1','./'+pkg],cwd=reference,
                                                  env=env,stdout=log,stderr=subprocess.STDOUT,timeout=240)
                    if baseline.returncode:
                        raise RuntimeError(f'grading infrastructure: unmodified {pkg} tests also failed; no selection')
    return dict(diff=diff, probes=bits, built=ok, changed_test_packages_passed=bool(runnable))


def main(root):
    # An explicitly archived pre-grading execution addendum may tighten the jail
    # and verify that the immutable/changed test suites ran. It cannot replace
    # the task, treatment commits, probe, workers, thresholds or judge rubric.
    addendum = root/'pregrade'
    for name in ('protocol.json', 'probe.py', 'replay.py', 'grade.py', 'jail.py'):
        archived = (addendum if addendum.exists() and name in ('grade.py','jail.py','replay.py') else root)/name
        if archived.read_bytes() != (HERE/name).read_bytes():
            raise ValueError(f'{name} changed since freeze')
    controls()
    runs = list(root.glob('*/repo'))
    assert len(runs) == 9
    random.SystemRandom().shuffle(runs)
    masked, links, activity = {}, {}, {}
    for i, repo in enumerate(runs, 1):
        run = repo.parent
        label = f'P{i}'
        activity[label] = audit(run)
        links[label] = run.name
    with dependencies() as modules, ProcessPoolExecutor(max_workers=3) as pool:
        results = pool.map(grade_artifact, (root/n for n in links.values()), [modules]*len(links))
        masked.update(zip(links, results))
    assert len({r['session_id'] for r in activity.values()}) == 9
    assert len({(r['version'], r['client_model'], tuple(r['tools'])) for r in activity.values()}) == 1
    packet = root/'blind.json'
    packet.write_text(json.dumps(masked, indent=2))
    (root/'activity.json').write_text(json.dumps(activity, indent=2))
    (root/'links.json').write_text(json.dumps(links))
    cwd = root/'judge-room'
    cwd.mkdir()
    # One separate model grades the shuffled population under the identical rubric, with no tools.
    request = json.dumps({'task': 'Fix the idle reminder hook regression without disturbing other status or sibling hooks.',
                          'rubric': P['judge_points'], 'probe_order': P['automated_points'], 'submissions': masked})
    system = ('Independent code grader. Use only the supplied anonymized patches and artifact outcomes. '
              'Grade each patch independently, not on a curve. No runnable-test point if changed_test_packages_passed is false. Return one JSON object keyed by P1 through P9. '
              'Values: {"points":[0 or 1,0 or 1],"reason":"short evidence for both"}. No other text.')
    verdict = model(cwd, root/'judge-private', P['judge'], system, request, '')
    verdict = re.sub(r'^```(?:json)?\s*|\s*```$', '', verdict.strip())
    scores = json.loads(verdict)
    assert scores.keys() == masked.keys() and all(len(s['points']) == 2 and all(type(b) is int and b in (0,1) for b in s['points']) for s in scores.values())
    assert all(not s['points'][0] or masked[k]['changed_test_packages_passed'] for k,s in scores.items())
    # Freeze the blind output before joining to the arm key.
    (root/'judge.json').write_text(json.dumps(scores, indent=2))
    key = json.loads((root/'key.json').read_text())
    totals = {a: [] for a in 'ABC'}
    evidence = {}
    code = set()
    for label, row in masked.items():
        run = root/links[label]
        arm = key[run.name]
        baseline = git(run/'repo', 'ls-tree', '-r', 'HEAD').decode().splitlines()
        docs = {line.split('\t')[1] for line in baseline} & set(DOCS)
        assert docs == (set(DOCS) if arm == 'A' else {'AGENTS.md'})
        code.add(tuple(l for l in baseline if l.split('\t')[1] not in DOCS))
        log = activity[label]
        artifact = run/'artifact/atc'
        evidence[label] = dict(arm=arm, initial_commit=git(run/'repo','rev-parse','HEAD').decode().strip(),
                               **row, judge=scores[label], tool_events=log['events'], system_digest=log['prompt_digest'],
                               artifact_digest=hashlib.sha256(artifact.read_bytes()).hexdigest() if row['built'] else None)
        total = sum(row['probes']) + sum(scores[label]['points'])
        totals[arm].append(total)
        print(label, arm, row['probes'], scores[label]['points'], total, scores[label]['reason'])
    assert len(code) == 1 and all(len(v) == 3 for v in totals.values())
    medians = {a: statistics.median(v) for a, v in totals.items()}
    winner = 'C'
    for a in ('B','A'):
        if medians[a] >= medians[winner] + 2:
            winner = a
    packed = json.dumps(dict(submissions=evidence, medians=medians, winner=winner), indent=2).encode()
    (root/'evidence.json.gz').write_bytes(gzip.compress(packed, mtime=0))
    print('Medians:', medians, 'selected:', winner)


def controls():
    for ref, expected in [('source', [0,0,0,1,1,0,0,1]), ('positive_control', [1]*8)]:
        with tempfile.TemporaryDirectory() as directory, dependencies() as modules:
            run = Path(directory)
            checkout(run/'repo', 'C', P[ref])
            bits = grade_artifact(run, modules)['probes']
            print(ref, bits)
            if bits != expected:
                for log in sorted((run/'artifact').glob('*.log')):
                    print(log.name, log.read_text()[-1500:], file=sys.stderr)
                raise SystemExit('control mismatch; check Go toolchain, cached modules and probe contract')


if __name__ == '__main__':
    if sys.argv[1:] == ['--controls']:
        controls()
    else:
        main(Path(sys.argv[1]).resolve())
