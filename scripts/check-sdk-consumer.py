#!/usr/bin/env python3
"""Verify an independent author consumes the candidate or published Go SDK.

Candidate archives include only tracked files from a clean Git checkout.
"""
from pathlib import Path
import argparse
import base64
import hashlib
import importlib.util
import json
import os
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent.parent
SOURCE_MANIFEST_SPEC = importlib.util.spec_from_file_location(
    'vilox_source_manifest_for_sdk_check', ROOT / 'scripts/source-manifest.py'
)
SOURCE_MANIFEST = importlib.util.module_from_spec(SOURCE_MANIFEST_SPEC)
SOURCE_MANIFEST_SPEC.loader.exec_module(SOURCE_MANIFEST)
MODULE_PATH = 'github.com/vilox-io/vilox'
PUBLIC_PROXY = 'https://proxy.golang.org'
PUBLIC_SUMDB = 'sum.golang.org'
MAX_MODULE_ZIP_BYTES = 500 << 20
VERSION_PATTERN = re.compile(
    r'(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)'
    r'(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?'
)
VCS_DIRS = {'.bzr', '.git', '.hg', '.svn'}
PRIVATE_FILES = {
    'AGENTS.local.md', '.env', 'go.work', 'go.work.sum', 'local.properties', 'signing.properties',
}
PRIVATE_SUFFIXES = {
    '.p12', '.p7b', '.cer', '.jks', '.keystore', '.pem', '.key',
    '.p8', '.pfx', '.mobileprovision', '.provisionprofile', '.hap', '.apk', '.ipa', '.dmg',
}


def read_go_mod(path):
    module = version = None
    section = None
    has_replace = False
    for raw in path.read_text().splitlines():
        line = raw.split('//', 1)[0].strip()
        if not line:
            continue
        if section == 'replace':
            if line == ')':
                section = None
            else:
                has_replace = True
            continue
        fields = line.split()
        if fields == ['replace', '('] or line.startswith('replace ('):
            section = 'replace'
            has_replace = True
            continue
        if fields[0] == 'replace':
            has_replace = True
            continue
        if len(fields) == 2 and fields[0] == 'module':
            module = fields[1]
        elif len(fields) == 2 and fields[0] == 'go':
            version = fields[1]
    if module is None or version is None:
        raise SystemExit('Candidate go.mod must declare both module and go directives')
    return module, version, has_replace


def proxy_element(value):
    return ''.join('!' + char.lower() if 'A' <= char <= 'Z' else char for char in value)


def git_paths(source, *arguments):
    result = subprocess.run(
        ['git', '-C', str(source), *arguments],
        capture_output=True,
    )
    if result.returncode:
        detail = result.stderr.decode('utf-8', 'replace').strip()
        raise SystemExit('Candidate source must be a Git checkout: ' + detail)
    return [part for part in result.stdout.split(b'\0') if part]


def validate_candidate_checkout(source):
    untracked = SOURCE_MANIFEST.untracked_source_files(source)
    if untracked:
        raise SystemExit('Candidate source roots contain untracked files: ' + ', '.join(untracked))
    staged = sorted(
        Path(os.fsdecode(path)).as_posix()
        for path in git_paths(source, 'diff', '--cached', '--name-only', '-z', 'HEAD', '--')
    )
    if staged:
        raise SystemExit('Candidate source has staged changes to tracked files: ' + ', '.join(staged))
    unstaged = sorted(
        Path(os.fsdecode(path)).as_posix()
        for path in git_paths(source, 'diff', '--name-only', '-z', '--')
    )
    if unstaged:
        raise SystemExit('Candidate source has working-tree changes to tracked files: ' + ', '.join(unstaged))


def candidate_files(source):
    validate_candidate_checkout(source)
    selected = {}
    symlinks = set()
    tracked = git_paths(
        source, 'ls-files', '-z', '--stage', '--cached'
    )
    for record in tracked:
        metadata, separator, raw_path = record.partition(b'\t')
        fields = metadata.decode('ascii').split()
        if not separator or len(fields) != 3:
            raise SystemExit('Unexpected git ls-files output')
        mode, _, stage = fields
        if stage != '0':
            raise SystemExit('Candidate source has unmerged tracked paths')
        relative = Path(os.fsdecode(raw_path))
        path = source / relative
        if mode == '120000':
            if os.path.lexists(path):
                symlinks.add(relative.as_posix())
            continue
        if mode not in {'100644', '100755'}:
            continue
        if not os.path.lexists(path):
            continue
        if path.is_symlink():
            symlinks.add(relative.as_posix())
            continue
        if not path.is_file():
            raise SystemExit('Candidate file is not regular: ' + relative.as_posix())
        if not path.resolve().is_relative_to(source):
            raise SystemExit('Candidate file resolves outside checkout: ' + relative.as_posix())
        selected[relative.as_posix()] = relative
    return [selected[name] for name in sorted(selected)], sorted(symlinks)


def go_at_least(version, wanted):
    match = re.match(r'^(\d+)\.(\d+)', version)
    if match is None:
        raise SystemExit('Unsupported go directive: ' + version)
    return (int(match.group(1)), int(match.group(2))) >= wanted


def is_vendored_package(name, modern):
    if modern and name == 'vendor/modules.txt':
        return True
    if name.startswith('vendor/'):
        rest = name[len('vendor/'):]
    else:
        marker = '/vendor/'
        offset = name.find(marker)
        if offset < 0:
            return False
        rest = name[offset + len(marker):]
    return '/' in rest


def is_private_file(relative):
    name = relative.name
    return (
        name in PRIVATE_FILES
        or name.startswith('.env')
        or relative.suffix.lower() in PRIVATE_SUFFIXES
    )


def module_files(source, go_version):
    files, symlinks = candidate_files(source)
    nested = {
        relative.parent for relative in files
        if relative.name == 'go.mod' and relative != Path('go.mod')
    }
    nested_prefixes = {directory.parts for directory in nested}
    modern_vendor = go_at_least(go_version, (1, 24))
    selected = []
    invalid_go_mods = []
    private = []
    total_bytes = 0
    for relative in files:
        parts = relative.parts
        if any(part in VCS_DIRS for part in parts):
            continue
        if any(parts[:index] in nested_prefixes for index in range(1, len(parts))):
            continue
        name = relative.as_posix()
        if name == '.hg_archival.txt':
            continue
        if is_vendored_package(name, modern_vendor):
            continue
        if relative.name.casefold() == 'go.mod' and name != 'go.mod':
            invalid_go_mods.append(name)
            continue
        if is_private_file(relative):
            private.append(name)
            continue
        data = (source / relative).read_bytes()
        total_bytes += len(data)
        if total_bytes > MAX_MODULE_ZIP_BYTES:
            raise SystemExit('Candidate module archive exceeds 500 MiB')
        selected.append((relative, data))
    if invalid_go_mods:
        raise SystemExit('Invalid go.mod paths in module archive: ' + ', '.join(invalid_go_mods))
    if private:
        raise SystemExit('Candidate module archive would publish local/private files: ' + ', '.join(private))
    names = {relative.as_posix() for relative, _ in selected}
    if 'go.mod' not in names or 'go.sum' not in names:
        raise SystemExit('Candidate module source must include root go.mod and go.sum')
    return selected, sorted('/'.join(directory.parts) for directory in nested), symlinks, total_bytes


def module_hash(selected, module, tag):
    digest = hashlib.sha256()
    prefix = f'{module}@{tag}/'
    for relative, data in sorted(selected, key=lambda item: prefix + item[0].as_posix()):
        file_digest = hashlib.sha256(data).hexdigest()
        digest.update(f'{file_digest}  {prefix}{relative.as_posix()}\n'.encode())
    return 'h1:' + base64.b64encode(digest.digest()).decode()


def write_module_proxy(proxy, source, module, version, go_mod, go_version):
    selected, nested, symlinks, total_bytes = module_files(source, go_version)
    directory = proxy / proxy_element(module) / '@v'
    directory.mkdir(parents=True)
    tag = 'v' + version
    archive = directory / (proxy_element(tag) + '.zip')
    with zipfile.ZipFile(archive, 'w', compression=zipfile.ZIP_DEFLATED) as bundle:
        for relative, data in selected:
            info = zipfile.ZipInfo(f'{module}@{tag}/{relative.as_posix()}', date_time=(1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            info.create_system = 3
            info.external_attr = 0o100644 << 16
            bundle.writestr(info, data)
    (directory / (proxy_element(tag) + '.mod')).write_bytes(go_mod)
    (directory / (proxy_element(tag) + '.info')).write_text(
        json.dumps({'Version': tag, 'Time': '2000-01-01T00:00:00Z'}) + '\n'
    )
    return {
        'selected': selected,
        'nested': nested,
        'symlinks': symlinks,
        'uncompressedBytes': total_bytes,
        'archiveHash': module_hash(selected, module, tag),
    }


def author_source(sdk_packages):
    imports = []
    for package in sdk_packages:
        if package == 'sdk/plugin':
            imports.append(f'\t"{MODULE_PATH}/{package}"')
        else:
            imports.append(f'\t_ "{MODULE_PATH}/{package}"')
    imported = '\n'.join(imports)
    return f'''package main

import (
\t"context"
\t"errors"

{imported}
)

func main() {{
\tplugin.Commands{{"echo": echo}}.Main()
}}

func echo(_ context.Context, input plugin.Object) (plugin.Object, error) {{
\tvalue, ok := input["value"]
\tif !ok {{
\t\treturn nil, errors.New("value is required")
\t}}
\treturn plugin.Object{{"echo": value}}, nil
}}
'''


def host_download_cache():
    env = os.environ.copy()
    env.update({'GOENV': 'off', 'GOWORK': 'off'})
    try:
        cache = subprocess.check_output(['go', 'env', 'GOMODCACHE'], text=True, env=env).strip()
    except (OSError, subprocess.SubprocessError):
        return None
    path = Path(cache) / 'cache' / 'download'
    return path.resolve() if path.is_dir() else None


def go_env(work, cache_name, *, proxy=None, offline=False, sumdb='off'):
    env = os.environ.copy()
    env.update({
        'CGO_ENABLED': '0',
        'GOENV': 'off',
        'GOFLAGS': '',
        'GONOPROXY': '',
        'GONOSUMDB': '',
        'GOPATH': str(work / cache_name / 'gopath'),
        'GOMODCACHE': str(work / cache_name / 'modcache'),
        'GOCACHE': str(work / cache_name / 'gocache'),
        'GOPRIVATE': '',
        'GOSUMDB': 'off' if offline else sumdb,
        'GOTOOLCHAIN': 'local',
        'GOWORK': 'off',
    })
    env['GOPROXY'] = 'off' if offline else proxy
    return env


def run(command, cwd, env, input_text=None):
    result = subprocess.run(command, cwd=cwd, env=env, input=input_text, text=True, capture_output=True)
    if result.returncode:
        detail = (result.stderr or result.stdout).strip()
        raise SystemExit(f'{command[0]} failed in author check: {detail}')
    return result.stdout


def nonstandard_deps(author, env, *packages):
    output = run(
        ['go', 'list', '-deps', '-f', '{{if not .Standard}}{{.ImportPath}}{{end}}', *packages],
        author,
        env,
    )
    return sorted(line.strip() for line in output.splitlines() if line.strip())


def expected_go_sum(author, module, tag):
    for line in (author / 'go.sum').read_text().splitlines():
        fields = line.split()
        if len(fields) == 3 and fields[0] == module and fields[1] == tag:
            return fields[2]
    raise SystemExit(f'Author go.sum has no checksum for {module} {tag}')


def author_go_mod(module, go_version, tag):
    return (
        'module example.com/vilox-author-check\n\n'
        f'go {go_version}\n\n'
        f'require {module} {tag}\n'
    )


def published_sdk_packages(module_dir):
    return sorted({
        path.parent.relative_to(module_dir).as_posix()
        for path in module_dir.glob('sdk/*/*.go')
        if path.is_file() and not path.name.endswith('_test.go')
    })


def verify_author(author, work, module, tag, sdk_packages, resolve_env, *, expected_sum, candidate_files=None):
    run(['go', 'mod', 'tidy'], author, resolve_env)
    run(['go', 'mod', 'verify'], author, resolve_env)
    author_mod = json.loads(run(['go', 'mod', 'edit', '-json'], author, resolve_env))
    if author_mod.get('Replace'):
        raise SystemExit('Author module must not contain replace directives')
    recorded_sum = expected_go_sum(author, module, tag)
    if recorded_sum != expected_sum:
        raise SystemExit('Author module did not consume the expected SDK archive')

    resolved = json.loads(run(['go', 'list', '-m', '-json', module], author, resolve_env))
    if resolved.get('Version') != tag or resolved.get('Replace'):
        raise SystemExit('Author module resolved a different SDK version or replacement')
    resolved_dir = Path(resolved.get('Dir', '')).resolve()
    if not resolved_dir.is_relative_to(Path(resolve_env['GOMODCACHE']).resolve()):
        raise SystemExit('Author module did not consume the isolated module cache')

    minimal_deps = nonstandard_deps(author, resolve_env, module + '/sdk/plugin')
    allowed_minimal = {module + '/sdk/plugin', module + '/sdk/types'}
    unexpected_minimal = sorted(dep for dep in minimal_deps if dep not in allowed_minimal)
    if unexpected_minimal:
        raise SystemExit('sdk/plugin must depend only on the standard library and sdk/types: ' +
                         ', '.join(unexpected_minimal))

    # Go commands cannot be imported by the author sample. Register them as
    # tools so go mod vendor includes their sources in the same byte checks.
    examples = run(
        ['go', 'list', '-mod=readonly', '-f', '{{if eq .Name "main"}}{{.ImportPath}}{{end}}',
         module + '/sdk/plugin/examples/...'],
        author,
        resolve_env,
    ).split()
    example_deps = []
    if examples:
        tools = [f'-tool={name}' for name in examples]
        run(['go', 'mod', 'edit', *tools], author, resolve_env)
        example_deps = nonstandard_deps(author, resolve_env, *examples)

    imports = nonstandard_deps(author, resolve_env, '.')
    sdk_imports = sorted(name for name in imports if name.startswith(module + '/sdk/'))
    missing_sdk = sorted(
        f'{module}/{package}' for package in sdk_packages
        if f'{module}/{package}' not in sdk_imports
    )
    if missing_sdk:
        raise SystemExit('Author SDK dependency graph is missing: ' + ', '.join(missing_sdk))
    engine_path = module + '/engine'
    if any(name == engine_path or name.startswith(engine_path + '/') for name in imports + example_deps):
        raise SystemExit('Author SDK dependency graph includes the Engine module')
    run(['go', 'mod', 'vendor'], author, resolve_env)

    module_lines = (author / 'vendor/modules.txt').read_text().splitlines()
    for line in module_lines:
        if line.startswith('# ') and ' => ' in line:
            raise SystemExit('Author vendor modules.txt contains a replacement: ' + line)
    if f'# {module} {tag}' not in module_lines:
        raise SystemExit(f'Author vendor modules.txt does not pin {module} {tag}')
    if candidate_files is not None:
        vendored_module = author / 'vendor' / Path(*module.split('/'))
        for relative, data in candidate_files:
            if relative.parts[0] != 'sdk' or relative.suffix != '.go' or relative.name.endswith('_test.go'):
                continue
            vendored = vendored_module / relative
            if not vendored.is_file() or vendored.read_bytes() != data:
                raise SystemExit('Author vendor does not match candidate SDK file: ' + relative.as_posix())

    offline_env = go_env(work, 'offline-cache', offline=True)
    binary = work / 'author-sample'
    build = ['go', 'build', '-mod=vendor', '-trimpath', '-buildvcs=false']
    run([*build, '-o', str(binary), '.'], author, offline_env)
    if examples:
        commands = work / 'example-tools'
        commands.mkdir()
        run([*build, '-o', str(commands), *examples], author, offline_env)
    vendored = json.loads(run(['go', 'list', '-mod=vendor', '-m', '-json', module], author, offline_env))
    if vendored.get('Version') != tag or vendored.get('Replace'):
        raise SystemExit('Offline vendor metadata resolved a different SDK version or replacement')
    response = json.loads(run(
        [str(binary), 'echo'], author, offline_env, input_text='{"value":9007199254740993}'
    ))
    if response != {'echo': 9007199254740993}:
        raise SystemExit('Offline author sample returned an unexpected result')
    return {
        'minimalSdkDeps': minimal_deps,
        'sdkImports': sdk_imports,
        'exampleTools': examples,
        'vendorBuild': 'offline',
        'invocation': 'passed',
    }


def check_candidate(source, requested_version):
    module, go_version, root_replace = read_go_mod(source / 'go.mod')
    if module != MODULE_PATH:
        raise SystemExit('Root go.mod module must be ' + MODULE_PATH)
    if root_replace:
        raise SystemExit('Candidate root go.mod must not contain replace directives')
    if requested_version:
        version = requested_version
    else:
        manifest = source / '.codex-plugin/plugin.json'
        if not manifest.is_file():
            raise SystemExit('Provide --version when the source has no .codex-plugin/plugin.json')
        version = json.loads(manifest.read_text())['version']
    if not isinstance(version, str) or not VERSION_PATTERN.fullmatch(version):
        raise SystemExit('Candidate version must be semantic X.Y.Z')
    tag = 'v' + version
    with tempfile.TemporaryDirectory(prefix='vilox-sdk-consumer-') as temporary:
        work = Path(temporary).resolve()
        proxy = work / 'proxy'
        archive = write_module_proxy(
            proxy, source, module, version, (source / 'go.mod').read_bytes(), go_version
        )
        selected = archive['selected']
        sdk_packages = sorted({
            relative.parent.as_posix()
            for relative, _ in selected
            if relative.suffix == '.go'
            and not relative.name.endswith('_test.go')
            and len(relative.parent.parts) == 2
            and relative.parent.parts[0] == 'sdk'
        })
        if 'sdk/plugin' not in sdk_packages:
            raise SystemExit('Candidate module source contains no sdk/plugin package')

        proxies = [proxy.as_uri()]
        cache = host_download_cache()
        if cache is not None:
            proxies.append(cache.as_uri())
        configured = os.environ.get('GOPROXY', '').strip()
        if configured and configured != 'off':
            proxies.append(configured)
        elif not configured:
            proxies.append('https://proxy.golang.org,direct')

        author = work / 'author'
        author.mkdir()
        (author / 'go.mod').write_text(author_go_mod(module, go_version, tag))
        (author / 'main.go').write_text(author_source(sdk_packages))

        resolve_env = go_env(work, 'author-cache', proxy=','.join(proxies), sumdb='off')
        verified = verify_author(
            author,
            work,
            module,
            tag,
            sdk_packages,
            resolve_env,
            expected_sum=archive['archiveHash'],
            candidate_files=selected,
        )
        print(json.dumps({
            'module': module,
            'version': tag,
            'archiveFiles': len(selected),
            'archiveBytes': archive['uncompressedBytes'],
            'archiveHash': archive['archiveHash'],
            'nestedModulesExcluded': archive['nested'],
            'symlinksExcluded': archive['symlinks'],
            'sdkPackages': sdk_packages,
            **verified,
        }, indent=2))


def check_published(tag):
    if not isinstance(tag, str) or not tag.startswith('v') or not VERSION_PATTERN.fullmatch(tag[1:]):
        raise SystemExit('Published version must be a semantic vX.Y.Z tag')
    with tempfile.TemporaryDirectory(prefix='vilox-sdk-consumer-') as temporary:
        work = Path(temporary).resolve()
        resolve_env = go_env(work, 'public-cache', proxy=PUBLIC_PROXY, sumdb=PUBLIC_SUMDB)
        go_version = run(['go', 'env', 'GOVERSION'], work, resolve_env).strip().split()[0]
        if go_version.startswith('go'):
            go_version = go_version[2:]

        author = work / 'author'
        author.mkdir()
        (author / 'go.mod').write_text(author_go_mod(MODULE_PATH, go_version, tag))
        download = json.loads(run(
            ['go', 'mod', 'download', '-json', f'{MODULE_PATH}@{tag}'],
            author,
            resolve_env,
        ))
        if download.get('Error'):
            raise SystemExit('Failed to download published SDK: ' + download['Error'])
        if download.get('Path') != MODULE_PATH or download.get('Version') != tag:
            raise SystemExit('Published SDK download resolved an unexpected module or version')
        expected_sum = download.get('Sum')
        if not isinstance(expected_sum, str) or not expected_sum.startswith('h1:'):
            raise SystemExit('Published SDK download returned no module checksum')
        module_dir = Path(download.get('Dir') or '').resolve()
        if not module_dir.is_relative_to(Path(resolve_env['GOMODCACHE']).resolve()):
            raise SystemExit('Published SDK did not download into the isolated module cache')
        sdk_packages = published_sdk_packages(module_dir)
        if 'sdk/plugin' not in sdk_packages:
            raise SystemExit('Published SDK contains no sdk/plugin package')
        (author / 'main.go').write_text(author_source(sdk_packages))
        verified = verify_author(
            author,
            work,
            MODULE_PATH,
            tag,
            sdk_packages,
            resolve_env,
            expected_sum=expected_sum,
        )
        print(json.dumps({
            'module': MODULE_PATH,
            'version': tag,
            'publicProxy': PUBLIC_PROXY,
            'checksumDatabase': PUBLIC_SUMDB,
            'sdkPackages': sdk_packages,
            **verified,
        }, indent=2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, help='candidate checkout; defaults to repository root')
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--version', help='candidate product version; defaults to .codex-plugin/plugin.json')
    mode.add_argument(
        '--published',
        metavar='TAG',
        help='published module tag to verify through the public Go proxy and checksum database',
    )
    args = parser.parse_args()
    if args.published is not None:
        if args.source is not None:
            parser.error('--source cannot be used with --published')
        check_published(args.published)
        return
    source = (args.source or ROOT).resolve(strict=True)
    check_candidate(source, args.version)


if __name__ == '__main__':
    main()
