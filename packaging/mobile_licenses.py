"""Observe resolved mobile artifacts, their POM inheritance and shipped notices."""
from pathlib import Path
import hashlib,io,json,os,re,shlex,subprocess,tempfile,urllib.request,xml.etree.ElementTree as ET,zipfile
from source_licenses import source_record

APACHE_URL='https://www.apache.org/licenses/LICENSE-2.0.txt'
APACHE_SHA='cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30'

def sha(data):return hashlib.sha256(data).hexdigest()

def fetch_verified(url, expected, cache, limit=256 * 1024):
    cache = Path(cache)
    cache.mkdir(parents=True, exist_ok=True)
    target = cache / expected
    if target.is_file():
        raw = target.read_bytes()
        if len(raw) > limit or sha(raw) != expected:
            raise ValueError('Cached source content differs')
        return target
    with urllib.request.urlopen(url, timeout=25) as response:
        if not response.url.startswith('https://'):
            raise ValueError('Unencrypted source redirect')
        raw = response.read(limit + 1)
    if len(raw) > limit or sha(raw) != expected:
        raise ValueError('Pinned source content differs')
    fd, name = tempfile.mkstemp(prefix='.source-', dir=cache)
    try:
        with os.fdopen(fd, 'wb') as out:
            out.write(raw)
            out.flush()
            os.fsync(out.fileno())
        os.replace(name, target)
    finally:
        Path(name).unlink(missing_ok=True)
    return target


def collect(root,output,cache):
    components=[];missing=[]
    def document(name,raw,kind='licenses'):
        identity=sha(raw);target=output/kind/identity;target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(raw)
        return {'name':name,'sha256':identity,'path':kind+'/'+identity}
    gradle=root/'.toolchains/gradle-8.13/bin/gradle'
    if not gradle.is_file():return [],[{'name':'Android runtime graph','reason':'Pinned Gradle tool unavailable'}]
    log=root/'.checks/android-runtime-inventory.log'
    with log.open('wb') as out:
        result=subprocess.run([str(gradle),'-p',str(root/'device/android'),'-I',str(root/'packaging/android-inventory.gradle'),':app:viloxRuntimeInventory','--no-daemon'],stdout=out,stderr=subprocess.STDOUT)
    if result.returncode:return [],[{'name':'Android runtime graph','reason':'Resolved Gradle inventory task failed','log':str(log)}]
    maven=Path.home()/'.gradle/caches/modules-2/files-2.1'
    def pom_chain(group,name,version,seen=None):
        seen=set() if seen is None else seen
        key=(group,name,version)
        if key in seen:raise ValueError('POM inheritance cycle')
        seen.add(key)
        files=sorted((maven/group/name/version).glob('*/*.pom'))
        if len(files)!=1:raise ValueError('Exact resolved POM unavailable or ambiguous')
        raw=files[0].read_bytes();tree=ET.fromstring(raw)
        licenses=[{'name':n.findtext('{*}name',''),'url':n.findtext('{*}url','')} for n in tree.findall('{*}licenses/{*}license')]
        documents=[document(':'.join(key)+'.pom',raw,'provenance')]
        parent=tree.find('{*}parent')
        if not licenses and parent is not None:
            licenses,inherited=pom_chain(*(parent.findtext('{*}'+x,'') for x in ['groupId','artifactId','version']),seen)
            documents+=inherited
        return licenses,documents
    def notices(raw,prefix=''):
        found=[]
        with zipfile.ZipFile(io.BytesIO(raw)) as archive:
            for member in archive.infolist():
                name=member.filename
                if member.is_dir():continue
                base=Path(name).name.lower()
                if any(base.startswith(word) for word in ['license','licence','notice','copying']):
                    if member.file_size>512*1024:raise ValueError('Unexpected notice size')
                    found.append(document(prefix+name,archive.read(member)))
                elif name=='classes.jar':found+=notices(archive.read(member),prefix+'classes.jar!/')
        return found
    observed={}
    for module in ['app']:
        for row in json.loads((root/f'.checks/android-runtime-{module}.json').read_text()):
            path=Path(row['file']);raw=path.read_bytes();identity=sha(raw)
            key=(row['group'],row['name'],row['version'],identity)
            if key in observed:observed[key]['consumers'].append('android:'+module);continue
            entry={'name':row['group']+':'+row['name'],'version':row['version'],'kind':'maven-native-runtime','consumers':['android:'+module],'artifactSha256':identity,'artifactType':row['type'],'classifier':row['classifier'],'observedLicenseFiles':[]}
            repo='https://dl.google.com/dl/android/maven2' if row['group'].startswith('androidx.') else 'https://repo.maven.apache.org/maven2'
            entry['sourceUrl']=repo+'/'+row['group'].replace('.','/')+'/'+row['name']+'/'+row['version']+'/'+path.name
            try:
                declarations,provenance=pom_chain(row['group'],row['name'],row['version'])
                entry['licenseDeclarations']=declarations;entry['metadataProvenance']=provenance
                entry['observedLicenseFiles']=notices(raw)
                # POM declarations establish applicability; the actual complete
                # terms are copied separately, never replaced by an SPDX label.
                if declarations and all('apache' in d['name'].lower() and ('2.0' in d['name'] or 'version 2' in d['name'].lower()) for d in declarations):
                    full=fetch_verified(APACHE_URL,APACHE_SHA,cache)
                    terms=document('Apache License 2.0 complete terms',full.read_bytes());terms['sourceUrl']=APACHE_URL
                    if terms['sha256'] not in {f['sha256'] for f in entry['observedLicenseFiles']}:entry['observedLicenseFiles'].append(terms)
                elif not entry['observedLicenseFiles']:raise ValueError('No observed complete license terms')
            except Exception as error:missing.append({'name':entry['name'],'version':entry['version'],'reason':'Mobile license/source inventory incomplete','errorType':type(error).__name__})
            components.append(entry);observed[key]=entry
    def local_ohpm(manifest,seen):
        resolved=[]
        data=json.loads(manifest.read_text())
        for name,spec in {**data.get('dependencies',{}),**data.get('dynamicDependencies',{})}.items():
            try:
                if not isinstance(spec,str) or not spec.startswith('file:'):
                    raise ValueError('External OHPM dependency lacks resolved artifact and notices')
                folder=(manifest.parent/spec[5:]).resolve()
                if not folder.is_relative_to(root.resolve()):raise ValueError('Local OHPM source escapes repository')
                package_file=folder/'oh-package.json5';package=json.loads(package_file.read_text())
                if package.get('name')!=name:raise ValueError('Local OHPM package identity differs')
                lock_file=manifest.parent/'oh-package-lock.json5';lock=json.loads(lock_file.read_text())
                matches=[p for p in lock.get('packages',{}).values() if p.get('name')==name and p.get('registryType')=='local' and (manifest.parent/p.get('resolved','')).resolve()==folder]
                if len(matches)!=1 or matches[0].get('version')!=package.get('version'):
                    raise ValueError('Local OHPM locked identity differs')
                resolved.append({'name':name,'version':package['version'],'sourcePath':folder.relative_to(root.resolve()).as_posix()})
                if folder in seen:continue
                seen.add(folder)
                types=(folder/package['types']).resolve()
                if not types.is_relative_to(folder) or not types.is_file():raise ValueError('Local OHPM types source unavailable')
                sources=[package_file,types,manifest,lock_file]
                native=re.fullmatch(r'lib(.+)\.so',name)
                if native:
                    profile=manifest.parent/'build-profile.json5'
                    native_path=json.loads(profile.read_text())['buildOption']['externalNativeOptions']['path']
                    cmake=(manifest.parent/native_path).resolve()
                    if not cmake.is_relative_to(root.resolve()):raise ValueError('Native build source escapes repository')
                    target=re.search(r'add_library\(\s*'+re.escape(native[1])+r'\s+SHARED\s+([^)]*)\)',cmake.read_text())
                    if not target:raise ValueError('Local native package lacks its declared build target')
                    sources += [profile,cmake]
                    for value in shlex.split(target[1]):
                        source=(cmake.parent/value).resolve()
                        if not source.is_relative_to(root.resolve()) or not source.is_file():raise ValueError('Native target source unavailable')
                        sources.append(source)
                components.append({'name':name,'version':package['version'],'kind':'first-party-ohpm-native-binding' if native else 'first-party-ohpm-package',
                    'declaredLicense':'Apache-2.0; source file notices apply','observedLicenseFiles':[document('repository '+p.name,p.read_bytes()) for p in [root/'LICENSE',root/'NOTICE']],
                    'sourceProvenance':{'ownership':'repository-source','sourcePath':folder.relative_to(root.resolve()).as_posix(),'sources':[source_record(p,root) for p in sources]}})
                resolved+=local_ohpm(package_file,seen)
            except Exception as error:
                missing.append({'name':name,'reason':'OHPM dependency source/license graph incomplete','declaredAt':manifest.relative_to(root).as_posix(),'errorType':type(error).__name__})
        return resolved
    # A file dependency must resolve to its declared, locked in-tree source;
    # native bindings must also point to the actual configured CMake target.
    for relative in ['device/harmony']:
        project=root/relative;declarations=[];resolved=[];seen=set()
        for file in [project/'oh-package.json5',project/'entry/oh-package.json5']:
            data=json.loads(file.read_text());declarations.append(document(file.relative_to(root).as_posix(),file.read_bytes(),'provenance'))
            resolved+=local_ohpm(file,seen)
            if set(data.get('devDependencies',{}))-{'@ohos/hypium'}:
                missing.append({'name':relative,'reason':'Unreviewed OHPM build dependency'})
        source='\n'.join(p.read_text() for folder in [project/'entry/src/main',project/'entry/src/ohosTest'] if folder.exists() for p in folder.rglob('*.ets'))
        if '@ohos/hypium' in source:missing.append({'name':relative,'reason':'Hypium import now participates in shipped native graph'})
        components.append({'name':relative+' OHPM runtime graph','version':'1','kind':'ohpm-native-runtime-graph','resolvedRuntimePackages':resolved,'metadataProvenance':declarations,'excludedBuildOnlyPackages':[{'name':'@ohos/hypium','version':'1.0.18','basis':'devDependency; no source import in main or shipped test runner'}]})
    return components,missing
