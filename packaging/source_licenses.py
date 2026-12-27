"""Provenance for repository-owned dependencies selected by actual local graphs."""
from pathlib import Path
import hashlib,json,subprocess


def source_record(path, root):
    path=path.resolve()
    return {'path':path.relative_to(root.resolve()).as_posix(),'sha256':hashlib.sha256(path.read_bytes()).hexdigest()}


def go_module_path(manifest, cwd):
    document=json.loads(subprocess.check_output(['go','mod','edit','-json',str(manifest)],cwd=cwd,text=True))
    return document['Module']['Path']


def license_title(license_text, notice_text):
    title = license_text.split('\n', 1)[0].strip()
    if not title or title not in notice_text:
        raise SystemExit('Repository LICENSE and NOTICE differ')
    return title


def repository_license(root):
    license_file = root / 'LICENSE'
    notice = root / 'NOTICE'
    title = license_title(license_file.read_text(), notice.read_text())
    return title, [license_file, notice]


def local_go_module(module, host_source, source_root, cache):
    """Engine's SDK must come from the root of the same frozen snapshot."""
    source_root = source_root.resolve()
    replacement = module.get('Replace', {})
    manifest = (source_root / 'go.mod').resolve()
    if (replacement.get('Path') != '..' or replacement.get('Version')
            or Path(replacement['Dir']).resolve() != source_root
            or not manifest.is_relative_to(source_root)
            or go_module_path(manifest, host_source) != module['Path']):
        raise SystemExit('Engine must build the root SDK from the same source snapshot')
    license_name, documents = repository_license(source_root)
    notices=[];sources=[]
    for source in sorted(module.get('_sources',set())):
        source=Path(source).resolve()
        record = source_record(source, source_root)
        sources.append(record)
        # Preserve the actual complete MIT override embedded in a compiled
        # source header, together with the source pointer and its upstream note.
        header=source.read_text().split('\npackage ',1)[0].splitlines()
        start=next((i for i,line in enumerate(header) if line.strip()=='// MIT License'),None)
        if start is None:continue
        block=header[start:]
        if any(line and not line.startswith('//') for line in block):
            raise ValueError('Inline license is not a complete leading source comment')
        terms='\n'.join(line[3:] if line.startswith('// ') else '' for line in block).strip()+'\n'
        if 'Permission is hereby granted' not in terms or 'SOFTWARE.' not in terms:
            raise ValueError('Incomplete inline MIT notice')
        target=cache/'local-source-notices'/(hashlib.sha256(terms.encode()).hexdigest()+'.txt')
        target.parent.mkdir(parents=True,exist_ok=True);target.write_text(terms)
        documents.append(target)
        notices.append({**record,'declaredLicense':'MIT','noticeSha256':hashlib.sha256(terms.encode()).hexdigest(),'sourceHeader':'\n'.join(header[:start]).strip()})
    return {'kind':'first-party-go-module','declaredLicense':license_name,'documents':documents,
            'sourceProvenance':{'ownership':'repository-source','localReplacement':replacement['Path'],
                'moduleManifest':source_record(manifest, source_root),
                'compiledSources':sources,'sourceNotices':notices}}
