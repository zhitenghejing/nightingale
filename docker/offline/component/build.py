"""Repackage two SHA-pinned archives with no engine. Keep all referenced blobs verbatim."""
import gzip
import io
import json
import shutil
import subprocess
import sys
import tarfile
from pathlib import Path

from release import APP, VPN, OLD_SUM, PATCH, VPN_ID, EXE, digest, sha, need

SRC = Path(__file__).resolve().parent
T = 1798179493

def put(out, name, source, mode=0o644):
    m = tarfile.TarInfo(name)
    m.mtime, m.mode = T, mode
    if isinstance(source, bytes):
        m.size = len(source)
        out.addfile(m, io.BytesIO(source))
    else:
        m.size = source.stat().st_size
        with source.open('rb') as f:
            out.addfile(m, f)

def archive(path, emit):
    with path.open('xb') as f, gzip.GzipFile(filename='', fileobj=f, mode='wb', mtime=0, compresslevel=1) as g:
        with tarfile.open(fileobj=g, mode='w|', format=tarfile.USTAR_FORMAT) as out:
            emit(out)

def verify_base(base):
    need(digest(base/'SHA256SUMS') == OLD_SUM, 'BASE')
    for line in (base/'SHA256SUMS').read_text().splitlines():
        h, name = line.split()
        need(digest(base/name) == h, 'BASE_CONTENT')

def mix(base, patch, work):
    verify_base(base)
    need(digest(patch) == PATCH, 'VPN_ARCHIVE')
    work.mkdir(mode=0o700)
    for path, name in ((base/'images.tar.gz','old'), (patch,'new')):
        with tarfile.open(path) as tf:
            for item in tf:
                if item.isdir():
                    continue
                need(item.isreg() and '..' not in Path(item.name).parts and not item.name.startswith('/'), 'MEMBER')
                p = work/name/item.name
                p.parent.mkdir(parents=True, exist_ok=True)
                with p.open('xb') as target:
                    shutil.copyfileobj(tf.extractfile(item), target)
                if item.name.startswith('blobs/'):
                    need(digest(p) == p.name, 'BLOB')
    def read(side, name):
        return json.loads((work/side/name).read_bytes())
    idx = read('old','index.json')
    rows = read('old','manifest.json')
    new, = read('new','index.json')['manifests']
    row, = read('new','manifest.json')
    need(new['digest'] == VPN_ID and row['RepoTags']==['local/n9e-site-vpn:'+VPN[:8]], 'VPN')
    images = {}
    names = {'pg':'db','prom':'prometheus'}
    keep = set()
    for i, d in enumerate(idx['manifests']):
        tag = d['annotations']['io.containerd.image.name'].removeprefix('docker.io/')
        m, = [x for x in rows if x['RepoTags']==[tag]]
        short = tag.split(':')[0].removeprefix('local/n9e-')
        service = names.get(short, short)
        images[service] = dict(tag=tag, id=d['digest'], config='sha256:'+Path(m['Config']).name)
        if service=='site-vpn':
            images['original-vpn']=images.pop(service)
            images[service]=dict(tag=row['RepoTags'][0],id=VPN_ID,config='sha256:'+Path(row['Config']).name)
            rows[rows.index(m)] = row
            idx['manifests'][i]=new
            omit={m['Config'],m['Layers'][-1],'blobs/sha256/'+d['digest'][7:]}
    def emit(out):
        for side in ('old','new'):
            for p in sorted((work/side/'blobs/sha256').iterdir()):
                path='blobs/sha256/'+p.name
                if path not in omit and path not in keep:
                    put(out,path,p)
                    keep.add(path)
        need(len(keep)==79,'BLOB_COUNT')
        put(out,'manifest.json',json.dumps(rows,separators=(',',':')).encode())
        put(out,'index.json',json.dumps(idx,separators=(',',':')).encode())
        put(out,'oci-layout',work/'old/oci-layout')
    archive(work/'images.tar.gz',emit)
    (work/'images.json').write_text(json.dumps(images,indent=2,sort_keys=True)+'\n')
    print('MIXED',digest(work/'images.tar.gz'),digest(work/'images.json'))

if __name__=='__main__' and sys.argv[1]=='mix':
    mix(*map(Path,sys.argv[2:]))

def replace(text, old, new):
    need(text.count(old)==1,'SOURCE_DRIFT')
    return text.replace(old,new)

def package(base, patch, work, target):
    from release import MIX, TABLE, manifest
    verify_base(base)
    need(digest(patch)==PATCH and digest(work/'images.tar.gz')==MIX and digest(SRC/'images.json')==TABLE,'INPUT')
    git=lambda *a: subprocess.check_output(['git',*a],cwd=SRC).decode().strip()
    rev=git('rev-parse','HEAD')
    need(not git('status','--porcelain') and git('merge-base',VPN,rev)==VPN,'REVISION')
    need(all(x.startswith('docker/offline/component/') for x in git('diff','--name-only',VPN,rev).splitlines()),'SCOPE')
    target.mkdir(mode=0o700)
    b=target/'bundle'
    b.mkdir(mode=0o700)
    def write(name,content):
        (b/name).write_text(content)
    def dump(name,obj):
        write(name,json.dumps(obj,sort_keys=True,indent=2)+'\n')
    def read(name):
        return (base/name).read_text()
    for l in read('SHA256SUMS').splitlines():
        name=l.split()[1][2:]
        if name in ('images.tar.gz','VERSION','images.txt','README.md','compose.yaml') or name.endswith('.sh') and name!='db-init.sh':
            continue
        (b/name).parent.mkdir(exist_ok=True,parents=True)
        shutil.copyfile(base/name,b/name)
    for n in ('images.json','baseline.sha256','release.py','README.md'):
        shutil.copyfile(SRC/n,b/n)
    shutil.copyfile(work/'images.tar.gz',b/'images.tar.gz')
    shutil.copyfile(patch,b/'site-vpn-only.tar.gz')
    write('VERSION',rev+'\n')
    dump('release.json',manifest(rev))
    write('compose.yaml',replace(read('compose.yaml'),'local/n9e-site-vpn:${BUILD}','local/n9e-site-vpn:'+VPN[:8]))
    write('images.txt',''.join(d['tag']+' amd64 '+d['id']+'\n' for k,d in
                             json.loads((b/'images.json').read_bytes()).items() if k!='original-vpn'))
    init=replace(read('prepare.sh'),'BUILD=$(head -c8 VERSION)','BUILD='+APP[:8])
    engine=read('install.sh').split('bash check-draw.sh --load')[0]
    need(engine.endswith('docker info >/dev/null\n'),'ENGINE_TEMPLATE')
    draw=read('check-draw.sh')
    draw=draw[:draw.index('rev=$(cat VERSION)')]+'image=local/n9e-app:'+APP[:8]+'\n'+draw[draw.index('while read -r'):]
    manage=replace(read('manage.sh'),'dc exec -T web wget -qO- http://127.0.0.1:8080/api/n9e/version | grep "$BUILD"',
                   '[[ $(dc exec -T web wget -qO- http://127.0.0.1:8080/api/n9e/version) == '+APP+' ]]')
    dump('steps.json',dict(prepare=init,engine=engine,draw=draw,manage=manage))
    for name, action in [('manage','manage "$@"'),('install','execute install'),('restore','execute restore'),
                         ('check-draw','manage draw')]:
        wrapper='#!/bin/bash\nset -euo pipefail\ncd "$(dirname "$0")"\n'
        if name!='manage':
            wrapper+='[[ $# == 0 ]] || exit 64\n'
        write(name+'.sh',wrapper+'exec /usr/bin/python3 -IB ./release.py '+action+'\n')
    for n in ['upgrade','prepare']:
        write(n+'.sh',"#!/bin/bash\necho 'HOLD use signed release.py only' >&2\nexit 64\n")
    write('SHA256SUMS',''.join(digest(p)+'  ./'+p.relative_to(b).as_posix()+'\n'
                               for p in sorted(b.rglob('*')) if p.is_file()))
    def emit(out):
        for p in sorted(b.rglob('*')):
            if p.is_file():
                mode=0o755 if p.name.endswith('.sh') or p.name=='docker-compose' else 0o644
                p.chmod(mode)
                put(out,'bundle/'+p.relative_to(b).as_posix(),p,mode)
    name=target/('nightingale-'+rev[:8]+'-linux-amd64.tar.gz')
    archive(name,emit)
    print(name.name,name.stat().st_size,digest(name),digest(b/'SHA256SUMS'))

if __name__=='__main__' and sys.argv[1]=='package':
    package(*map(Path,sys.argv[2:]))
