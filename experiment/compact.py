"""What each run said, short enough to send. usage: python3 -I compact.py RESULTS"""
import glob, json, os, sys
for file in sorted(glob.glob(os.path.join(sys.argv[1], '*.json'))):
    r = json.load(open(file))
    if 'judgment' in r:
        steps = [' '.join(filter(None, [s['action'], (s.get('request') or {}).get('method'), (s.get('request') or {}).get('path')])) for s in r['judgment']['steps']]
        print(json.dumps({'arm': r['arm'], 'run': r['run'], 'tokens': r['tokens'], 'steps': steps, 'assessment': r['judgment']['assessment'][:300]}, ensure_ascii=False))
        continue
    v = r['review']
    print(json.dumps({'id': r['id'], 'arm': r['arm'], 'run': r['run'], 'tokens': r['tokens'], 'seconds': r['seconds'], 'verdict': v['verdict'], 'summary': v['summary'],
                      'blocking': [[f['title'], f['file'], f['line'], f['detail'][:700]] for f in v['findings'] if f['blocking']],
                      'other': [[f['title'], f['file'], f['line']] for f in v['findings'] if not f['blocking']]}, ensure_ascii=False))
