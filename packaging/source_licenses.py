"""Provenance for repository-owned dependencies selected by actual local graphs."""
from pathlib import Path
import hashlib,json,subprocess


def source_record(path, root):
    path=path.resolve()
    return {'path':path.relative_to(root.resolve()).as_posix(),'sha256':hashlib.sha256(path.read_bytes()).hexdigest()}


def local_go_module(module, host_source, root, cache):
    """A namespace alone is insufficient: require an actual in-tree replace and matching go.mod."""
    replacement=module.get('Replace',{})
    if not replacement or replacement.get('Version') or not replacement.get('Dir'):
        return None
    host_source=host_source.resolve();folder=Path(replacement['Dir']).resolve()
    if not folder.is_relative_to(host_source):
        return None
    parent=json.loads(subprocess.check_output(['go','mod','edit','-json'],cwd=host_source,text=True))['Module']['Path']
    manifest=folder/'go.mod'
    declared=json.loads(subprocess.check_output(['go','mod','edit','-json',str(manifest)],cwd=host_source,text=True))['Module']['Path']
    if declared!=module['Path'] or not declared.startswith(parent+'/'):
        return None
    documents=[root/'LICENSE',root/'NOTICE'];notices=[];sources=[]
    for source in sorted(module.get('_sources',set())):
        source=Path(source).resolve()
        if not source.is_relative_to(folder):
            raise ValueError('Local Go source escaped its owning module')
        record={'path':'engine/'+source.relative_to(host_source).as_posix(),'sha256':hashlib.sha256(source.read_bytes()).hexdigest()}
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
    return {'kind':'first-party-go-module','declaredLicense':'Apache-2.0; source file notices apply','documents':documents,
            'sourceProvenance':{'ownership':'repository-source','localReplacement':replacement['Path'],
                'moduleManifest':{'path':'engine/'+manifest.relative_to(host_source).as_posix(),'sha256':hashlib.sha256(manifest.read_bytes()).hexdigest()},
                'compiledSources':sources,'sourceNotices':notices}}
