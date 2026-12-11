#!/usr/bin/env python3
"""
extract_route_map.py <JSDIR> <OUTDIR>

Busca en los chunks JS descargados objetos del estilo routeMap / routeLink:
  KEY:{name:"...",link:"/path"}

Escribe route_map.json — build_perm_tree.py lo usa para resolver las referencias de alias.
"""
import re, json, os, sys, glob

def main():
    if len(sys.argv) < 3:
        print("uso: extract_route_map.py <JSDIR> <OUTDIR>")
        sys.exit(1)
    jsdir, outdir = sys.argv[1], sys.argv[2]
    os.makedirs(outdir, exist_ok=True)

    best = {}
    best_file = None
    pat = re.compile(r'([A-Z_][A-Z0-9_]*):\{name:"([^"]*)",link:"([^"]+)"')

    for fp in glob.glob(os.path.join(jsdir, '*.js')):
        try:
            txt = open(fp, encoding='utf-8', errors='ignore').read()
        except Exception:
            continue
        hits = pat.findall(txt)
        if len(hits) > len(best):
            best = {k: {'name': n, 'link': l} for k, n, l in hits}
            best_file = fp

    if not best:
        print('[!] no se encontró ningún patrón routeMap — amplía la expresión regular o busca manualmente con grep')
        sys.exit(1)

    out = os.path.join(outdir, 'route_map.json')
    json.dump(best, open(out, 'w', encoding='utf-8'), ensure_ascii=False, indent=2)
    print(f'[+] {len(best)} rutas de {os.path.basename(best_file)} -> {out}')

if __name__ == '__main__':
    main()
