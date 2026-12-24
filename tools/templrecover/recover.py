#!/usr/bin/env python3
"""Rebuild a .templ source file from a templ-generated *_templ.go file.

Recovery tool, used once (30 Sep 2026) to restore web/views/payroll.templ,
wa_panel.templ and customer_import.templ after a scripted rewrite truncated them.

    OUT=/tmp/recovered python3 recover.py web/views/payroll_templ.go

It regenerates a file whole -- never a line range -- and the result should be
checked with compare.py against the generated file it came from before it is put
in place. See README.md.


The generated Go is a faithful record of the original template: literal text is
emitted verbatim through templruntime.WriteString, expressions through
templ.JoinStringErrs / templ.ResolveAttributeValue / templ.JoinURLErrs, and
components through .Render. This walks the generated component function bodies
and re-emits the templ source, then lets `templ fmt` normalise layout.
"""
import os
import re
import sys

FW = "templ_7745c5c3_"
warnings = []


def unquote_go(s: str) -> str:
    """Decode a Go double-quoted string literal (already stripped of quotes)."""
    out = []
    i = 0
    n = len(s)
    simple = {'n': '\n', 't': '\t', 'r': '\r', 'a': '\a', 'b': '\b', 'f': '\f',
              'v': '\v', '\\': '\\', '"': '"', "'": "'"}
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
        elif e == 'U':
            out.append(chr(int(s[i + 1:i + 9], 16)))
            i += 9
        else:  # unknown escape: keep verbatim
            out.append(e)
            i += 1
    return ''.join(out)


def brace_delta(line: str) -> int:
    """Net brace count outside of string/rune literals and comments."""
    i, delta, n = 0, 0, len(line)
    quote = None
    while i < n:
        c = line[i]
        if quote == '"':
            if c == '\\':
                i += 2
                continue
            if c == '"':
                quote = None
            i += 1
            continue
        if quote == '`':
            if c == '`':
                quote = None
            i += 1
            continue
        if c == '"':
            quote = '"'
            i += 1
            continue
        if c == '`':
            quote = '`'
            i += 1
            continue
        if c == '/' and i + 1 < n and line[i + 1] == '/':
            break
        if c == '{':
            delta += 1
        elif c == '}':
            delta -= 1
        i += 1
    return delta


SKIP_OPEN = [
    re.compile(r'^\s*if %sErr != nil \{$' % FW),
    re.compile(r'^\s*if !%sIsBuffer \{$' % FW),
    re.compile(r'^\s*if %sVar\d+ == nil \{$' % FW),
    re.compile(r'^\s*if %sCtxErr := ctx\.Err\(\); %sCtxErr != nil \{$' % (FW, FW)),
]

RE_WRITESTR = re.compile(r'^\s*%sErr = templruntime\.WriteString\(%sBuffer, \d+, ("(?:[^"\\]|\\.)*")\)$' % (FW, FW))
RE_RENDER = re.compile(r'^\s*%sErr = (?P<expr>.+)\.Render\(ctx, %sBuffer\)$' % (FW, FW))
RE_VARDECL = re.compile(r'^\s*var (?P<v>%sVar\d+) (?P<type>.+)$' % FW)
RE_VARASSIGN = re.compile(r'^\s*(?P<v>%sVar\d+), %sErr = (?P<rhs>.+)$' % (FW, FW))
WRAPPERS = (
    'templ.JoinStringErrs',
    'templ.ResolveAttributeValue',
    'templ.JoinURLErrs',
    'templruntime.SanitizeStyleAttributeValues',
)
RE_CSSDECL = re.compile(r'^\s*var (?P<v>%sVar\d+) = \[\]any\{(?P<items>.*)\}$' % FW)
RE_RENDERCSS = re.compile(r'^\s*%sErr = templ\.RenderCSSItems\(ctx, %sBuffer, %sVar\d+\.\.\.\)$' % (FW, FW, FW))
RE_ATTRSPREAD = re.compile(r'^\s*%sErr = templ\.RenderAttributes\(ctx, %sBuffer, (?P<expr>.+)\)$' % (FW, FW))
RE_WRITEVAR = re.compile(r'^\s*_, %sErr = %sBuffer\.WriteString\((?P<arg>.+)\)$' % (FW, FW))
RE_FUNC = re.compile(r'^func (?P<name>\w+)\((?P<args>.*)\) templ\.Component \{$')
RE_IMPORT = re.compile(r'^\s*"([^"]+)"$|^\s*import "([^"]+)"$')


def skip_block(lines, i):
    """i points at a line opening a Go block; return index just past its close."""
    depth = 0
    while i < len(lines):
        depth += brace_delta(lines[i])
        i += 1
        if depth <= 0:
            return i
    raise ValueError("unterminated block at %d" % i)


def convert_body(lines, start, end):
    """Convert generated statements lines[start:end] into templ source pieces."""
    pieces = []           # ('lit', text) | ('tok', text)
    emitters = []         # indentation depth of template-level if/for blocks
    css_vars = {}
    i = start
    while i < end:
        line = lines[i]

        m = RE_WRITESTR.match(line)
        if m:
            pieces.append(('lit', unquote_go(m.group(1)[1:-1])))
            i += 1
            continue

        m = RE_CSSDECL.match(line)
        if m:
            css_vars[m.group('v')] = m.group('items')
            i += 1
            if i < end and RE_RENDERCSS.match(lines[i]):
                i += 1
            if i < end and SKIP_OPEN[0].match(lines[i]):
                i = skip_block(lines, i)
            continue

        m = RE_VARDECL.match(line)
        if m:
            var = m.group('v')
            expr = None
            j = i + 1
            while j < end:
                am = RE_VARASSIGN.match(lines[j])
                if am and am.group('v') == var:
                    rhs = am.group('rhs').strip()
                    if rhs.startswith('templ.CSSClasses(') and rhs.endswith(').String()'):
                        rhs = rhs[len('templ.CSSClasses('):-len(').String()')]
                    for wrapper in WRAPPERS:
                        if rhs.startswith(wrapper + '(') and rhs.endswith(')'):
                            expr = rhs[len(wrapper) + 1:-1]
                            break
                    else:
                        raise ValueError('unrecognised expression %r' % rhs)
                    cm = re.match(r'^templ\.CSSClasses\((%sVar\d+)\)(\.String\(\))?$' % FW, expr)
                    if cm:
                        if cm.group(1) not in css_vars:
                            raise ValueError('unknown css var %s' % cm.group(1))
                        # templ turns a class={ expr } into the CSSClasses machinery, so
                        # the original source is the bare expression.
                        expr = css_vars[cm.group(1)]
                    j += 1
                    break
                j += 1
            else:
                raise ValueError("no assignment for %s" % var)
            # skip the error guard and find the write
            while j < end and not RE_WRITEVAR.match(lines[j]):
                if SKIP_OPEN[0].match(lines[j]):
                    j = skip_block(lines, j)
                    continue
                j += 1
            if j >= end:
                raise ValueError("no write for %s" % var)
            wm = RE_WRITEVAR.match(lines[j])
            warg = wm.group('arg')
            warg = re.sub(r'^templ\.EscapeString\((.*)\)$', r'\1', warg)
            if warg != var:
                raise ValueError("unexpected write arg %r for %s" % (warg, var))
            pieces.append(('tok', '{ %s }' % expr))
            j += 1
            if j < end and SKIP_OPEN[0].match(lines[j]):
                j = skip_block(lines, j)
            i = j
            continue

        m = RE_ATTRSPREAD.match(line)
        if m:
            pieces.append(('tok', '{ %s... }' % m.group('expr')))
            i += 1
            continue

        m = RE_RENDER.match(line)
        if m:
            pieces.append(('tok', '@' + m.group('expr')))
            i += 1
            continue

        if any(p.match(line) for p in SKIP_OPEN):
            i = skip_block(lines, i)
            continue

        stripped = line.strip()
        if stripped.startswith('return nil') or stripped == '})':
            break

        # template-level control flow
        if re.match(r'^\s*(if |for )', line) and line.rstrip().endswith('{'):
            pieces.append(('tok', '@@OPEN@@' + stripped))
            emitters.append(1)
            i += 1
            continue
        if re.match(r'^\s*\} else if .*\{$', line) or stripped == '} else {':
            pieces.append(('tok', '@@OPEN@@' + stripped))
            i += 1
            continue
        if stripped == '}':
            if emitters:
                emitters.pop()
                pieces.append(('tok', '@@CLOSE@@}'))
            i += 1
            continue

        # anything else is generated boilerplate
        i += 1
    if emitters:
        raise ValueError("%d unclosed template block(s)" % len(emitters))
    return pieces


def pieces_to_source(pieces):
    """Turn the recovered piece stream into templ source.

    templ's whitespace rules, verified against the generator:

      * whitespace between a text node and an element/component is trimmed;
      * between text and an expression or a control-flow block it collapses to
        one space;
      * between two elements it collapses to one space.

    So the pieces are emitted as one exact character stream, and a line is
    broken only where templ requires it: after @component (the parser otherwise
    swallows the following word into the expression), and around if/for blocks.
    At a break that lands in text we drop one space, because the newline itself
    renders as that space.
    """
    # drop the quotes templ emits around an interpolated attribute value
    for k, (kind, text) in enumerate(pieces):
        if kind != 'tok' or not text.startswith('{ ') or text.endswith('... }'):
            continue
        if k == 0 or k + 1 >= len(pieces):
            continue
        prev, nxt = pieces[k - 1], pieces[k + 1]
        if prev[0] == 'lit' and prev[1].endswith('="') and nxt[0] == 'lit' and nxt[1].startswith('"'):
            pieces[k - 1] = ('lit', prev[1][:-1])
            pieces[k + 1] = ('lit', nxt[1][1:])

    out = []
    indent = 1

    def drop_one_space():
        if out and out[-1].endswith(' '):
            out[-1] = out[-1][:-1]

    def break_line():
        out.append('\n' + '\t' * indent)

    def next_lit_starts_ws(idx):
        return idx + 1 < len(pieces) and pieces[idx + 1][0] == 'lit' \
            and pieces[idx + 1][1][:1] in (' ', '\t', '\n')

    for i, (kind, text) in enumerate(pieces):
        if kind == 'lit':
            out.append(text)
            continue
        if text.startswith('@@OPEN@@'):
            stmt = text[len('@@OPEN@@'):]
            drop_one_space()
            break_line()
            out.append(stmt)
            if not stmt.startswith('} else'):
                indent += 1
            break_line()
            if next_lit_starts_ws(i):
                warnings.append('text after control-open starts with whitespace')
            continue
        if text.startswith('@@CLOSE@@'):
            drop_one_space()
            indent = max(1, indent - 1)
            break_line()
            out.append('}')
            break_line()
            if next_lit_starts_ws(i):
                warnings.append('text after block close starts with whitespace')
            continue
        out.append(text)
        if text.startswith('@'):
            # a component must not be followed by bare text on the same line
            break_line()
            if next_lit_starts_ws(i):
                warnings.append('text after @component starts with whitespace')
    return out


def convert_file(path):
    src = open(path).read()
    lines = src.splitlines()

    imports = []
    for line in lines:
        m = re.match(r'^\s*import "([^"]+)"$', line)
        if m:
            if not m.group(1).startswith('github.com/a-h/templ'):
                imports.append(m.group(1))
            continue
        m = re.match(r'^\s*"([^"]+)"$', line)
        if m and not m.group(1).startswith('github.com/a-h/templ'):
            imports.append(m.group(1))

    blocks = []
    for i, line in enumerate(lines):
        m = RE_FUNC.match(line)
        if not m:
            continue
        # preceding doc comments
        doc = []
        k = i - 1
        while k >= 0 and lines[k].strip().startswith('//'):
            doc.insert(0, lines[k].strip())
            k -= 1
        # end of function
        depth = 0
        j = i
        while j < len(lines):
            depth += brace_delta(lines[j])
            j += 1
            if depth <= 0:
                break
        body_start = i + 1
        # skip the GeneratedTemplate preamble up to ClearChildren
        while body_start < j and 'templ.ClearChildren(ctx)' not in lines[body_start]:
            body_start += 1
        body_start += 1
        blocks.append((m.group('name'), m.group('args'), doc, body_start, j))

    out = ['package views', '']
    if imports:
        out.append('import (')
        for imp in imports:
            out.append('\t"%s"' % imp)
        out.append(')')
        out.append('')

    for name, args, doc, body_start, body_end in blocks:
        for d in doc:
            out.append(d)
        out.append('templ %s(%s) {' % (name, args))
        body = ''.join(pieces_to_source(convert_body(lines, body_start, body_end)))
        out.append('\t' + body)
        out.append('}')
        out.append('')
    return '\n'.join(out).rstrip('\n') + '\n'


if __name__ == '__main__':
    for p in sys.argv[1:]:
        outdir = os.environ.get('OUT', '.')
        dest = os.path.join(outdir, os.path.basename(re.sub(r'_templ\.go$', '.templ', p)))
        os.makedirs(outdir, exist_ok=True)
        open(dest, 'w').write(convert_file(p))
        print('wrote', dest)
