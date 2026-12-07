"""Builds Graph's compact gazetteer from GeoNames cities1000.txt, countryInfo.txt and admin1CodesASCII.txt.

Output TSV lines (gzip): name, lat, lon, country code, admin1 name, population, alternate names (|-separated).
Alternate names are kept only in Latin script, folded-unique (at most 200 per place), so card cities such
as "Lisboa" or "Wien" match. A second file lists countries: code, ISO3, name.
"""
import gzip
import sys
import unicodedata

cities, countries, admin1, out_cities, out_countries = sys.argv[1:6]


def latin(s):
    for ch in s:
        if ch.isalpha():
            try:
                if 'LATIN' not in unicodedata.name(ch):
                    return False
            except ValueError:
                return False
    return True


def fold(s):
    s = unicodedata.normalize('NFKD', s)
    s = ''.join(c for c in s if not unicodedata.combining(c))
    return ' '.join(s.lower().split())


adm = {}
with open(admin1, encoding='utf-8') as f:
    for line in f:
        p = line.rstrip('\n').split('\t')
        if len(p) >= 2:
            adm[p[0]] = p[1]

rows = []
with open(cities, encoding='utf-8') as f:
    for line in f:
        p = line.rstrip('\n').split('\t')
        if len(p) < 15:
            continue
        name, ascii_, alts = p[1], p[2], p[3]
        lat, lon, cc, a1, pop = p[4], p[5], p[8], p[10], p[14]
        seen = {fold(name)}
        keep = []
        for a in [ascii_] + alts.split(','):
            a = a.strip()
            if not a or len(a) > 40 or not latin(a) or any(ch.isdigit() for ch in a):
                continue
            k = fold(a)
            if k in seen:
                continue
            seen.add(k)
            keep.append(a)
            if len(keep) >= 200:
                break
        rows.append('\t'.join([name, '%.4f' % float(lat), '%.4f' % float(lon), cc, adm.get(cc + '.' + a1, ''), pop,
                               '|'.join(keep)]))

rows.sort()
with gzip.GzipFile(out_cities, 'wb', mtime=0) as g:
    g.write(('\n'.join(rows) + '\n').encode('utf-8'))

crow = []
with open(countries, encoding='utf-8') as f:
    for line in f:
        if line.startswith('#'):
            continue
        p = line.rstrip('\n').split('\t')
        if len(p) > 4:
            crow.append('\t'.join([p[0], p[1], p[4]]))
with open(out_countries, 'w', encoding='utf-8') as f:
    f.write('\n'.join(sorted(crow)) + '\n')
print(len(rows), 'places,', len(crow), 'countries')
