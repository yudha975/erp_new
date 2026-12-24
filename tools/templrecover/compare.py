#!/usr/bin/env python3
"""Extract an ordered markup stream from a templ-generated Go file and diff two of them."""
import re
import sys

FW = "templ_7745c5c3_"
RE_LIT = re.compile(r'WriteString\(%sBuffer, \d+, ("(?:[^"\\]|\\.)*")\)' % FW)
RE_EXPR = re.compile(r'%sVar\d+, %sErr = (templ\.JoinStringErrs|templ\.ResolveAttributeValue|templ\.JoinURLErrs|templruntime\.SanitizeStyleAttributeValues)\((.+)\)$' % (FW, FW))
RE_CMP = re.compile(r'%sErr = (.+)\.Render\(ctx, %sBuffer\)$' % (FW, FW))
RE_ATTR = re.compile(r'%sErr = templ\.RenderAttributes\(ctx, %sBuffer, (.+)\)$' % (FW, FW))
RE_CTRL = re.compile(r'^\s*(if |for |\} else|\} else if )')
RE_FUNC = re.compile(r'^func (\w+)\(')


def unquote(s):
    out, i, n = [], 0, len(s)
    simple = {'n': '\n', 't': '\t', 'r': '\r', '"': '"', '\\': '\\', "'": "'"}
    while i < n:
        c = s[i]
        if c != '\\':
            out.append(c)
            i += 1
            continue
        i += 1
        e = s[i]
        if e in simple:
            out.append(simple[e])
            i += 1
        elif e == 'x':
            out.append(chr(int(s[i + 1:i + 3], 16)))
            i += 3
        elif e == 'u':
            out.append(chr(int(s[i + 1:i + 5], 16)))
            i += 5
        else:
            out.append(e)
            i += 1
    return ''.join(out)


def norm(expr):
    return re.sub(r'%sVar\d+' % FW, 'VAR', expr)


def stream(path):
    lines = open(path).read().splitlines()
    out = []
    fn = None
    for line in lines:
        m = RE_FUNC.match(line)
        if m:
            fn = m.group(1)
            out.append(('FUNC', fn))
            continue
        if fn is None:
            continue
        m = RE_LIT.search(line)
        if m:
            out.append(('LIT', unquote(m.group(1)[1:-1])))
            continue
        m = RE_EXPR.search(line.strip())
        if m:
            out.append(('EXPR', norm(m.group(1).split('.')[-1] + ':' + m.group(2))))
            continue
        m = RE_CMP.search(line.strip())
        if m:
            out.append(('CMP', norm(m.group(1))))
            continue
        m = RE_ATTR.search(line.strip())
        if m:
            out.append(('ATTR', norm(m.group(1))))
            continue
        if RE_CTRL.match(line) and 'Err != nil' not in line and 'IsBuffer' not in line and '== nil' not in line:
            out.append(('CTRL', norm(line.strip())))
    return out


a = stream(sys.argv[1])
b = stream(sys.argv[2])
if a == b:
    print('IDENTICAL (%d stream items)' % len(a))
    sys.exit(0)

import difflib
print('DIFFERENT: %d vs %d items' % (len(a), len(b)))
for line in list(difflib.unified_diff([repr(x) for x in a], [repr(x) for x in b],
                                      'stale', 'regenerated', lineterm='', n=2))[:120]:
    print(line)
