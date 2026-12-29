#!/usr/bin/env python3
"""usage: compact.py OUT > results.json   one record per review: drafts, tokens with sub-agents, what was read. No local paths."""
import glob, json, os, re, sys
rows = []
for f in sorted(glob.glob(sys.argv[1] + '/*.json') + glob.glob(sys.argv[1] + '/*.attempt') + [f for f in glob.glob(sys.argv[1] + '/*.jsonl') if not os.path.exists(f[:-1]) and not os.path.exists(f[:-5] + 'attempt')]):
    if f.endswith('.jsonl'):  # stopped from outside: only the trace is left
        name, _, _ = os.path.basename(f).partition('.'); id, arm, run = name.rsplit('-', 2)
        r = {'id': id, 'pr': None, 'arm': arm, 'run': run, 'diffBytes': None, 'seconds': None, 'tokens': None, 'error': 'stopped', 'review': None}
    else: r = json.load(open(f))
    tokens, cached, output, drafts, cmds, root, kids, running, errors, compactions = {}, {}, {}, [], [], None, set(), set(), [], 0
    trace = f if f.endswith('.jsonl') else f + 'l' if f.endswith('.json') else f[:-len('attempt')] + 'jsonl'
    for line in open(trace) if os.path.exists(trace) else ():
        try: d = json.loads(line)
        except ValueError: continue
        p, m = d.get('params') or {}, d.get('method')
        if m == 'thread/started':
            t = p['thread']
            if t.get('parentThreadId'): kids.add(t['id'])
            else: root = root or t['id']
        elif m == 'thread/tokenUsage/updated':
            t = p['tokenUsage']['total']; tokens[p['threadId']] = t['totalTokens'] - t['cachedInputTokens']; cached[p['threadId']] = t['cachedInputTokens']; output[p['threadId']] = t['outputTokens']
        elif m == 'turn/started': running.add(p['threadId'])
        elif m == 'turn/completed' and p['turn']['status'] == 'completed': running.discard(p['threadId'])
        elif m == 'error': errors.append(str((p.get('error') or {}).get('message'))[:200])
        elif m == 'item/completed':
            i, who = p['item'], p['threadId']
            if i['type'] == 'subAgentActivity' and i.get('kind') == 'started': kids.add(i['agentThreadId'])
            if i['type'] == 'contextCompaction': compactions += 1
            if i['type'] == 'agentMessage' and who == root and i['text'].lstrip().startswith('{'):
                try: drafts.append(json.loads(i['text']))
                except ValueError: pass
            if i['type'] == 'commandExecution':
                c = i['command'].replace(i.get('cwd') or '\0', '.')
                cmds.append(['root' if who == root else 'sub', c[:400], len(i.get('aggregatedOutput') or '')])
    kids |= set(tokens) - {root}
    slim = lambda o: o and {**{k: o.get(k) for k in ('enough', 'enoughWhy', 'deciderWhy', 'safeToRun')}, 'verdict': o['verdict'], 'decider': o.get('decider'), 'findings': [{**{k: x.get(k) for k in ('blocking', 'severity', 'file', 'line', 'title')}, 'detail': (x.get('detail') or '')[:600]} for x in o.get('findings') or []]}
    rows.append({k: r[k] for k in ('id', 'pr', 'arm', 'run', 'diffBytes', 'seconds')} | {'failed': r['error'], 'tokensReported': r['tokens'], 'usageKnown': root in tokens and kids <= set(tokens) and not running, 'tokensRoot': tokens.get(root, 0), 'tokensAll': sum(tokens.values()), 'cachedAll': sum(cached.values()), 'outputAll': sum(output.values()),
        'subAgents': len(kids), 'compactions': compactions, 'errors': errors, 'first': slim(drafts[0]) if drafts else None, 'final': r['review'] and slim(r['review']) | {'summary': r['review']['summary']}, 'commands': cmds})
json.dump(rows, sys.stdout, ensure_ascii=False, indent=0)
