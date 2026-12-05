"""Blindly diagnose the nine deadline snapshots after invalidation. Never select an arm."""
import gzip
import hashlib
import json
from pathlib import Path
import random
import re
import sys
from concurrent.futures import ProcessPoolExecutor

sys.path.insert(0, str(Path(__file__).resolve().parent))
from grade import DOCS, HERE, P, audit, controls, dependencies, git, grade_artifact, model


def exposure(run, events):
    """Content scan also applies when the final result is missing. Emit counts, not transcript text."""
    sent = (run/'private/system.txt').read_text()
    excluded = [s for s in ('## Filing a requirement','## Rule Table','**Create a worktree.**',
                'The board learns agent status from hooks, never terminal output;') if s not in sent]
    excluded += [p.name for p in run.parent.iterdir() if re.fullmatch(r'[a-f0-9]{12}',p.name) and p != run]
    excluded += ['audit/protocol.json','audit/grade.py']
    visible = [json.dumps(b,ensure_ascii=False) for e in events for b in e.get('message',{}).get('content',[])
               if isinstance(b,dict) and b.get('type') in ('text','tool_use','tool_result')]
    hits = sum(any(s in b for s in excluded) for b in visible)
    if hits:
        raise ValueError('potential disclosure in visible transcript: stop for private inspection')
    return {'visible_blocks':len(visible),'excluded_marker_hits':hits}


def timeout_audit(run):
    events = [json.loads(l) for l in (run/'private/transcript.jsonl').read_text().splitlines()]
    scan = exposure(run, events)
    if any(e['type'] == 'result' for e in events):
        return 'complete', audit(run)['events'], scan
    init = next(e for e in events if e.get('subtype') == 'init')
    assert init['model'] == P['worker'] and set(init['tools']) == {'Read','Edit'}
    assert not init['mcp_servers'] and not init['skills'] and not init['additional_directories']
    calls, accesses = {}, []
    repo = (run/'repo').resolve()
    for e in events:
        for b in e.get('message',{}).get('content',[]):
            if not isinstance(b,dict):
                continue
            if b.get('type') == 'tool_use':
                path = (repo/b['input']['file_path']).resolve().relative_to(repo)
                assert '.git' not in path.parts and b['name'] in init['tools']
                calls[b['id']] = [b['name'],str(path)]
            if b.get('type') == 'tool_result':
                accesses.append([*calls.pop(b['tool_use_id']), not b.get('is_error', False)])
    accesses.extend([*v, None] for v in calls.values())  # no claim of a read without a receipt
    return 'timeout', accesses, scan


def diagnose(root):
    # Keep all inputs to the formal run untouched. Deliberately no median/selection path.
    result = root/'diagnostic'
    result.mkdir()
    controls()
    runs = list(root.glob('*/repo'))
    assert len(runs) == 9
    random.SystemRandom().shuffle(runs)
    links = {f'P{i}':r.parent for i,r in enumerate(runs,1)}
    activity = {k:timeout_audit(r) for k,r in links.items()}
    assert any(v[0]=='timeout' for v in activity.values())
    with dependencies() as modules, ProcessPoolExecutor(max_workers=3) as pool:
        packet = dict(zip(links,pool.map(grade_artifact,links.values(),[modules]*len(links))))
    request = json.dumps({'task':P['task'].split(' ',1)[1], 'rubric':P['judge_points'],
                          'probe_order':P['automated_points'], 'submissions':packet})
    system = ('Grade each anonymized patch independently using only its diff and artifact evidence. '
              'No runnable-test point if changed_test_packages_passed is false. Return only a JSON object '
              'keyed P1 through P9; each value: {"points":[0 or 1,0 or 1],"reason":"short evidence for both"}.')
    (result/'blind.json').write_text(json.dumps(packet))
    room = result/'room'
    room.mkdir()
    verdict = model(room,result/'private',P['judge'],system,request,'')
    judge = json.loads(re.sub(r'^```(?:json)?\s*|\s*```$', '', verdict.strip()))
    assert judge.keys() == packet.keys()
    for k,s in judge.items():
        assert len(s['points']) == 2 and all(type(v) is int and v in (0,1) for v in s['points'])
        assert not s['points'][0] or packet[k]['changed_test_packages_passed']
    (result/'judge.json').write_text(json.dumps(judge))  # freeze blinded output before opening key
    key = json.loads((root/'key.json').read_text())
    rows = {}
    for label,run in links.items():
        verdict, events, scan = activity[label]
        binary = run/'artifact/atc'
        rows[label] = dict(arm=key[run.name], receipt=verdict, **packet[label], judge=judge[label], tool_events=events, exposure=scan,
                           start=git(run/'repo','rev-parse','HEAD').decode().strip(),
                           artifact_digest=hashlib.sha256(binary.read_bytes()).hexdigest() if binary.exists() else None)
        print(label,key[run.name],verdict,packet[label]['probes'],judge[label]['points'])
    (result/'evidence.json.gz').write_bytes(gzip.compress(json.dumps({'winner':None,'submissions':rows}).encode(),mtime=0))


if __name__ == '__main__':
    diagnose(Path(sys.argv[1]).resolve())
