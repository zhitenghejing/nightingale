"""Offline RC1 component transition. No registry access, no site enrollment."""
import fcntl
import http.client
import os
import platform
import re
import shutil
import socket
import stat
import subprocess
import sys
import tarfile
import time
import hashlib
import json
from pathlib import Path

APP = '80972cfe6de8520be63c9d145aacfb156bbb537d'
VPN = '978f27630e6180d75b996331bdd8ddf3255b225f'
OLD_SUM = 'f9fb0d17c5bdcc59372c69bba0192c4fa73cfc05fcfd6511690e327f2a79f63a'
PATCH = '840e337bacc5f0d75f892d9f3107feba55b933ca99f27462f4a2db467a4d62af'
VPN_ID = 'sha256:03e226684f024118c2c87d189625bfde79c251ef039c201f66afd859c68c704b'
EXE = '38a17561106e9a051caf8cdadbc00b4884008ef4606f713477100b8371fde207'
HERE = Path(__file__).resolve().parent

class Hold(Exception):
    pass

def need(ok, reason):
    if not ok:
        raise Hold(reason)

def app_version(raw):
    need(raw == APP.encode(), 'APPLICATION_VERSION')

def sha(raw):
    return hashlib.sha256(raw).hexdigest()

def digest(path):
    with path.open('rb') as f:
        return hashlib.file_digest(f, 'sha256').hexdigest()

MIX = '9a808ff2adc1db2a6512c2dbbe103955723a7b93f129b31b438ae9ac52e00cfd'
TABLE = 'd3e747f2cceec183899177de4d718f9ea28f28433ddce82504b8e94bf75964c7'
ROOT = Path('/opt/nightingale')
DATA = Path('/data/nightingale')
TRUST = Path('/etc/n9e-rc1')
SAVE = Path('/opt/n9e-h109-before')
ENGINE = '/opt/n9e-engine/bin/docker'
PROJECT = 'n9eoffline'
SERVICE = 'site-vpn'
ENV = {'PATH':'/opt/n9e-engine/bin:/usr/sbin:/usr/bin:/sbin:/bin','HOME':'/nonexistent',
       'LANG':'C','DOCKER_CONFIG':'/nonexistent'}
HEX = r'[0-9a-f]{64}'

def unpaired(obj):
    need(obj == {'status':{'configured':True,'enabled':True,'state':'unpaired'}}
         and obj['status']['enabled'] is True and obj['status']['configured'] is True, 'PAIR_STATE')

def unique(pairs):
    need(len(dict(pairs)) == len(pairs), 'DUPLICATE')
    return dict(pairs)

def parse(raw):
    return json.loads(raw, object_pairs_hook=unique)

def regular(p):
    s = p.lstat()
    need(stat.S_ISREG(s.st_mode) and s.st_nlink == 1 and p.resolve() == p, 'FILE')

def secure(p, directory=False):
    if not directory:
        regular(p)
    for part in [p, *p.parents]:
        s = part.lstat()
        need(s.st_uid == 0 and not s.st_mode & 0o022 and not stat.S_ISLNK(s.st_mode), 'OWNER')
    if directory:
        need(p.is_dir(), 'DIRECTORY')

def sums(raw):
    result = {}
    for line in raw.decode().splitlines():
        h, name = line.split('  ./')
        need(re.fullmatch(HEX,h) and name not in result and
             re.fullmatch('[a-zA-Z0-9._+/~-]+',name) and not name.startswith('/') and
             '..' not in name.split('/') and str(Path(name))==name, 'INDEX')
        result[name] = h
    return result

def table():
    need(digest(HERE/'images.json')==TABLE, 'IMAGE_TABLE')
    return parse((HERE/'images.json').read_bytes())

def manifest(rev):
    return dict(schema=1,release=rev,application=APP,connector=VPN,architecture='linux/amd64',
                connectorBinary=EXE,images=MIX,component=PATCH,inventory=TABLE,baseline=OLD_SUM)

def inventory(root, expected, installed=False):
    regular(root/'SHA256SUMS')
    raw = (root/'SHA256SUMS').read_bytes()
    need(sha(raw)==expected, 'MANIFEST')
    rows = sums(raw)
    allowed = set(rows) | {'SHA256SUMS'} | ({'.env'} if installed else set())
    files = set()
    for p in root.rglob('*'):
        need(not p.is_symlink(), 'LINK')
        n = p.relative_to(root).as_posix()
        if p.is_dir():
            need(n in ('runtime','runtime/rpms'), 'EXTRA_DIR')
        else:
            regular(p)
            files.add(n)
    need(files==allowed, 'MEMBERS')
    for name,h in rows.items():
        need(digest(root/name)==h, 'CONTENT')
    return rows

def audit(root, expected, installed=False):
    rows = inventory(root,expected,installed)
    rev = (root/'VERSION').read_text().rstrip('\n')
    need(re.fullmatch('[a-f0-9]{40}',rev) and rev not in (APP,VPN), 'RELEASE_VERSION')
    need(parse((root/'release.json').read_bytes()) == manifest(rev), 'COMPONENTS')
    need(rows['images.tar.gz']==MIX and rows['site-vpn-only.tar.gz']==PATCH and
         rows['images.json']==TABLE and rows['baseline.sha256']==OLD_SUM, 'PAYLOAD')
    wanted = {v['tag']+' amd64 '+v['id'] for k,v in table().items() if k!='original-vpn'}
    lines = (root/'images.txt').read_text().splitlines()
    need(set(lines)==wanted and len(lines)==7, 'TAGS')
    base = sums((root/'baseline.sha256').read_bytes())
    for k in base:
        if k.startswith('runtime/') or k in ('nginx.conf','config.template','collector.template',
                                              'db-init.sh','prometheus.yml','lan.yaml'):
            need(rows[k]==base[k],'BASE_COMPONENT')
    return rows

def cmd(*args, cwd=ROOT, timeout=60, data=None):
    out = subprocess.run(args, cwd=cwd, env=ENV, input=data, stdout=subprocess.PIPE,
                         stderr=subprocess.DEVNULL, timeout=timeout, check=False)
    need(out.returncode==0, 'COMMAND')
    return out.stdout

def signed(name):
    key = TRUST/'approver.pem'
    body = TRUST/(name+'.json')
    sig = TRUST/(name+'.sig')
    for path in (key,body,sig):
        need(path.is_file(), 'NO_APPROVAL')
        secure(path)
        need(0 < path.stat().st_size < 16384, 'SIGNATURE_INPUT')
    raw = body.read_bytes()
    cmd('/usr/bin/openssl','dgst','-sha256','-verify',str(key),'-signature',str(sig),
        cwd=HERE,data=raw)
    return parse(raw)

def release_approval():
    obj = signed('release')
    rev = (HERE/'VERSION').read_text().strip()
    expected = digest(HERE/'SHA256SUMS')
    need(obj == dict(scope='N9E-RC1-40',manifest=expected,**manifest(rev)), 'RELEASE_APPROVAL')
    return expected

def machine():
    import uuid
    token=Path('/sys/class/dmi/id/product_uuid').read_text().strip().lower()
    need(str(uuid.UUID(token))==token and uuid.UUID(token).int!=0,'MACHINE')
    return sha(token.encode())

def archive_pin():
    path=Path('/var/lib/n9e-rc1/rc1.tar.gz')
    secure(path)
    return digest(path)

def permit(action, expected, binding, backup):
    ticket = signed(action)
    expires = ticket.pop('until',None)
    need(type(expires) is int and time.time()<expires, 'EXPIRED')
    need(ticket == dict(action=action,manifest=expected,machine=machine(),root=str(ROOT),
                        baseline=binding,backup=backup,archive=archive_pin(),scope='N9E-RC1-40'), 'TICKET')
    return expires

def consume(action, expires):
    need(time.time()<expires,'EXPIRED')
    receipt=Path('/var/lib/n9e-rc1')/('used-'+digest(TRUST/(action+'.json')))
    secure(receipt.parent,True)
    need(not os.path.lexists(receipt),'USED')
    receipt.mkdir(mode=0o700)
    seal_dir(receipt.parent)

def docker(*args,timeout=60):
    return cmd(ENGINE,'--host','unix:///var/run/docker.sock',*args,cwd=HERE,timeout=timeout)

def tags():
    result = {}
    for row in docker('image','ls','--no-trunc','--format','{{.Repository}}:{{.Tag}} {{.ID}}').decode().splitlines():
        name, image = row.split()
        if name.startswith('local/n9e-'):
            need(name not in result, 'DUP_TAG')
            result[name] = image
    return result

def check_images(source=False):
    index = tags()
    for key,d in table().items():
        if key == ('site-vpn' if source else 'original-vpn'):
            continue
        need(index.get(d['tag'])==d['id'], 'IMAGE_ID')
        actual = docker('image','inspect','--format','{{.Os}}/{{.Architecture}} {{.Id}}',d['tag']).decode().strip()
        need(actual=='linux/amd64 '+d['id'], 'IMAGE_PLATFORM')

def status():
    path = DATA/'vpn-run/control.sock'
    need(stat.S_ISSOCK(path.lstat().st_mode) and path.resolve()==path, 'SOCKET')
    with socket.socket(socket.AF_UNIX) as sock:
        sock.settimeout(4)
        sock.connect(str(path))
        sock.sendall(b'GET /status HTTP/1.1\r\nHost: connector\r\nConnection: close\r\n\r\n')
        resp = http.client.HTTPResponse(sock)
        resp.begin()
        need(resp.status==200,'STATUS')
        unpaired(parse(resp.read(4096)))

def empty_state(active):
    state, run = DATA/'vpn-state', DATA/'vpn-run'
    for path in (state,run):
        secure(path,True)
    need(stat.S_IMODE(state.stat().st_mode)==0o700 and not any(state.iterdir()), 'STATE_NOT_EMPTY')
    entries = {f.name for f in run.iterdir()}
    need(entries == ({'control.sock'} if active else set()), 'RUNTIME')
    if active:
        status()

def import_needed(index):
    d = table()[SERVICE]
    need(d['tag'] not in index or index[d['tag']]==d['id'],'TAG_COLLISION')
    return d['tag'] not in index

def env_contract(raw):
    need(b'\r' not in raw and raw.endswith(b'\n'),'ENV_FORMAT')
    lines = raw.decode().splitlines()
    need(lines[:3]==['DATA='+str(DATA),'BUILD='+APP[:8],'LISTEN=127.0.0.1'] and len(lines)==6, 'BASE_ENV')
    for name, line in zip(('PG_ADMIN','PG_APP','REDIS_PASS'),lines[3:]):
        need(re.fullmatch(name+'=[a-f0-9]{48}',line), 'ENV_FORMAT')

def configuration():
    secure(ROOT/'.env')
    env_contract((ROOT/'.env').read_bytes())
    paths = [ROOT/'.env', DATA/'.initialized', *(DATA/'config'/x for x in
            ('config.toml','collector.toml','redis.conf'))]
    for p in paths:
        secure(p)
    return sha(''.join(digest(p) for p in paths).encode())

def running():
    ids = docker('ps','-aq','--no-trunc','--filter','label=com.docker.compose.project='+PROJECT).decode().splitlines()
    need(sorted(ids)==sorted(docker('ps','-aq','--no-trunc').decode().splitlines()),'NOT_DEDICATED')
    need(6<=len(ids)<=7 and all(re.fullmatch(HEX,x) for x in ids),'CONTAINER_COUNT')
    fmt = '{{.ID}} {{index .Config.Labels "com.docker.compose.service"}} {{index .Config.Labels "com.docker.compose.project.working_dir"}} {{.Config.Image}} {{.Image}} {{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} {{.RestartCount}} {{json .Mounts}}'
    rows = {}
    for raw in docker('container','inspect','--format',fmt,*ids).decode().splitlines():
        cid,service,work,tag,image,state,health,restarts,mounts=raw.split(' ',8)
        need(cid in ids and work==str(ROOT) and service not in rows,'PROJECT')
        rows[service]=(cid,tag,image,state,health,restarts,parse(mounts))
    need(len(rows)==len(ids),'INVENTORY')
    need(set(ids)=={x[0] for x in rows.values()},'BINDING')
    return rows

def mounts_for(service):
    pairs={
        'db':[('pg','/var/lib/postgresql/data',True),('@db-init.sh','/docker-entrypoint-initdb.d/01-db.sh',False)],
        'redis':[('redis','/data',True),('config/redis.conf','/run/redis.conf',False)],
        'prometheus':[('prom','/prometheus',True),('@prometheus.yml','/etc/prometheus/prometheus.yml',False)],
        'web':[('@nginx.conf','/etc/nginx/conf.d/default.conf',False)],
        'app':[('vpn-run','/run/n9e-site-vpn',False),('config/config.toml','/app/etc/config.toml',False),
               *[(n,'/app/'+n,True) for n in ('data','logs','skill','code')]],
        'collector':[('/proc','/host/proc',False),('/sys','/host/sys',False),
                     ('config/collector.toml','/agent/conf/config.toml',False)],
        SERVICE:[('vpn-run','/run/n9e-site-vpn',True),('vpn-state','/var/lib/n9e-site-vpn',True)]}
    return sorted(('bind',str(ROOT/n[1:] if n.startswith('@') else DATA/n),dest,rw)
                  for n,dest,rw in pairs[service])

def assess(rows, target, relaxed=False):
    t = table()
    expected = set(t)-{'original-vpn'}
    need(set(rows)==expected or (relaxed and set(rows)==expected-{SERVICE}), 'SERVICES')
    keep = {}
    for name,(cid,tag,image,state,health,restarts,mounts) in rows.items():
        need(re.fullmatch(HEX,cid),'ID')
        vpn = name==SERVICE
        d = t['original-vpn' if vpn and not target else name]
        if vpn and relaxed and tag==t['original-vpn']['tag']:
            d=t['original-vpn']
        need(tag==d['tag'] and image in (d['id'],d['config']), 'RUNNING_IMAGE')
        mapping=sorted((m['Type'],m['Source'],m['Destination'],m['RW']) for m in mounts)
        need(mapping==mounts_for(name),'MOUNTS')
        if vpn:
            if relaxed:
                need(state in ('running','exited','created'), 'TRANSITION')
                continue
        else:
            need(all(m['Source']!=str(DATA/'vpn-state') for m in mounts),'SHARED_STATE')
            keep[name]=(cid,tag,image,restarts,mapping)
        need(state=='running' and health==('none' if name in ('web','collector') else 'healthy'), 'HEALTH')
    need(len({row[0] for row in rows.values()})==len(rows),'DUP_CONTAINER')
    return sha(json.dumps(keep,sort_keys=True).encode())

def live_version(rows):
    app_version(docker('exec',rows['web'][0],'wget','-qO-','http://127.0.0.1:8080/api/n9e/version'))

def state_snapshot(target, relaxed=False):
    rows=running()
    keep=assess(rows,target,relaxed)
    live_version(rows)
    vpn=rows.get(SERVICE)
    active=bool(vpn and vpn[3]=='running')
    empty_state(active)
    return dict(six=keep,config=configuration()), vpn

def seal_dir(path):
    fd=os.open(path,os.O_DIRECTORY|os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)

def copy_exclusive(source, dest):
    with source.open('rb') as a, dest.open('xb') as b:
        shutil.copyfileobj(a,b,1024*1024)
        os.fchmod(b.fileno(),0o700 if source.stat().st_mode & 0o111 else 0o600)
        os.fsync(b.fileno())
    need(digest(source)==digest(dest),'COPY')

def preserve(stamp):
    SAVE.mkdir(mode=0o700)
    original=SAVE/'bundle'
    original.mkdir(mode=0o700)
    for name in [*sums((HERE/'baseline.sha256').read_bytes()),'SHA256SUMS']:
        dst=original/name
        dst.parent.mkdir(parents=True,exist_ok=True)
        copy_exclusive(ROOT/name,dst)
    inventory(original,OLD_SUM)
    for d in [original/'runtime/rpms',original/'runtime',original]:
        seal_dir(d)
    with (SAVE/'guard.json').open('x') as out:
        json.dump(stamp,out,sort_keys=True)
        out.flush()
        os.fsync(out.fileno())
    seal_dir(SAVE)
    seal_dir(SAVE.parent)

def backup_guard():
    secure(SAVE,True)
    secure(SAVE/'guard.json')
    inventory(SAVE/'bundle',OLD_SUM)
    return parse((SAVE/'guard.json').read_bytes())

def replaceable(expected):
    old = sums((HERE/'baseline.sha256').read_bytes())
    new = sums((HERE/'SHA256SUMS').read_bytes())
    old['SHA256SUMS']=OLD_SUM
    new['SHA256SUMS']=expected
    need(old.keys()<=new.keys(),'DROPPED_FILE')
    for name in set(new)|{'.env'}:
        p=ROOT/name
        if name not in old and not p.exists():
            continue
        secure(p)
        if name!='.env':
            need(digest(p) in {old.get(name),new[name]},'UNKNOWN_DRIFT')
    for p in ROOT.rglob('*'):
        name=p.relative_to(ROOT).as_posix()
        need(not p.is_symlink() and (name in new or name in ('.env','runtime','runtime/rpms')), 'EXTRA')
    return [n for n in sorted(new) if n!='SHA256SUMS' and old.get(n)!=new[n]]+['SHA256SUMS']

def switch_files(expected,reverse):
    # Only release-owned files differ. No replacement of live bind mounts or .env.
    changed=replaceable(expected)
    src=SAVE/'bundle' if reverse else HERE
    need(SAVE.stat().st_dev==ROOT.stat().st_dev, 'FILESYSTEM')
    for name in changed:
        need('/' not in name and name not in ('.env','nginx.conf','prometheus.yml','db-init.sh'),'MOUNT')
        p=ROOT/name
        if (src/name).exists():
            temp=SAVE/('stage-'+os.urandom(12).hex())
            copy_exclusive(src/name,temp)
            os.replace(temp,p)
        elif reverse and p.exists():
            os.rename(p,SAVE/('retained-'+os.urandom(12).hex()))
        seal_dir(ROOT)
    inventory(ROOT, OLD_SUM if reverse else expected, True)

def compose_vpn():
    cmd(str(ROOT/'runtime/docker-compose'),'-p',PROJECT,'-f','compose.yaml','--profile','vpn',
        'up','-d','--no-deps','--no-build','--force-recreate','--pull','never',
        '--wait','--wait-timeout','120',SERVICE,timeout=180)

def transition(expected, reverse, snapshot, vpn, expires):
    if not reverse:
        preserve(snapshot)
        need(state_snapshot(False)==(snapshot,vpn),'PRESERVE_DRIFT')
        need(time.time()<expires,'EXPIRED')
        if import_needed(tags()):
            need(digest(HERE/'site-vpn-only.tar.gz')==PATCH,'DELTA')
            docker('load','-i',str(HERE/'site-vpn-only.tar.gz'),timeout=120)
        check_images()
    need(backup_guard()==snapshot,'PRESERVATION')
    need(state_snapshot(reverse, reverse)==(snapshot,vpn),'RACE')
    need(time.time()<expires,'EXPIRED')
    if reverse:
        (SAVE/'reverting').touch(mode=0o600)
        seal_dir(SAVE)
    if vpn and vpn[3]=='running':
        # No kill escalation: signal TERM once and require a clean exit.
        docker('stop','--timeout=-1',vpn[0],timeout=50)
        need(docker('wait',vpn[0],timeout=45).strip()==b'0','STOP')
    rows=running()
    need(assess(rows,reverse,True)==snapshot['six'] and configuration()==snapshot['config'],'DRIFT')
    if vpn:
        need(rows[SERVICE][:3]==vpn[:3] and rows[SERVICE][3] in ('created','exited'),'STOP_BINDING')
    else:
        need(SERVICE not in rows, 'APPEARED')
    empty_state(False)
    switch_files(expected, reverse)
    empty_state(False)
    check_images(source=reverse)
    compose_vpn()
    after,new=state_snapshot(not reverse)
    need(after==snapshot and new and (not vpn or new[0]!=vpn[0]),'POST')
    (SAVE/('rolled-back' if reverse else 'committed')).touch(mode=0o600,exist_ok=False)
    seal_dir(SAVE)

def shell(name,*args,limit=600):
    # Only signed, hashed scripts inside the trusted release. No caller shell fragments.
    body=parse((HERE/'steps.json').read_bytes())[name]
    output=cmd('/bin/bash','-c',body,str(ROOT/name),*args,timeout=limit)
    if name=='manage' and args and args[0]=='vpn-check':
        matches=re.findall(rb'^site-vpn OK, enabled=(True|False), state=([a-z_]+)$',output,re.M)
        need(len(matches)==1 and matches[0][1] in (b'unpaired',b'connected',b'connecting',b'disconnected',b'expired',b'disabled'),'CONTROL')
        print('VPN',*(x.decode() for x in matches[0]))

def backup_file():
    f=Path('/var/lib/n9e-rc1/before.tar.gz')
    secure(f)
    need(not f.stat().st_mode & 0o077, 'BACKUP_PERMISSIONS')
    side=Path(str(f)+'.sha256')
    secure(side)
    h=digest(f)
    need(side.read_text().split()==[h,str(f)],'BACKUP_DIGEST')
    return f,h

def inspect_archive(f, base, source, require_empty=True):
    # No extraction. Only regular files and directories from the approved cold archive.
    prefix=str(DATA).lstrip('/')
    required={'.env','compose.yaml','VERSION','nginx.conf','prometheus.yml','db-init.sh'}
    seen=set()
    with tarfile.open(f,mode='r|gz',bufsize=262144) as tar:
        for m in tar:
            n=m.name
            need(n not in seen and n==str(Path(n)) and '..' not in Path(n).parts and
                 not m.issparse() and (m.isfile() or m.isdir()) and not m.mode & 0o6000,'BACKUP_MEMBER')
            seen.add(n)
            if n in required:
                need(m.isfile() and m.size<100000,'BACKUP_FILE')
                b=tar.extractfile(m).read()
                if n=='.env':
                    env_contract(b)
                    if source:
                        need(b==(ROOT/n).read_bytes(),'ARCHIVE_ENV')
                else:
                    need(sha(b)==base[n],'ARCHIVE_VERSION')
            else:
                need(n==prefix or n.startswith(prefix+'/'),'ARCHIVE_SCOPE')
                if n in (prefix,prefix+'/vpn-state',prefix+'/vpn-run'):
                    need(m.isdir(),'ARCHIVE_DIR')
                if require_empty:
                    need(not n.startswith((prefix+'/vpn-state/',prefix+'/vpn-run/')),'ARCHIVE_PAIRED')
    need(required | {prefix,prefix+'/.initialized',prefix+'/vpn-state',prefix+'/vpn-run',
                     prefix+'/config/config.toml',prefix+'/config/collector.toml',prefix+'/config/redis.conf'} <= seen,'ARCHIVE_MISSING')

def gated_change(action, expected, execute):
    reverse=action=='rollback'
    need(os.path.ismount(DATA.parent),'DATA_MOUNT')
    need(HERE==Path('/opt/n9e-h109-candidate'),'STAGING')
    secure(ROOT,True)
    need(Path('/dev/net/tun').is_char_device() and Path(ENGINE).is_file(),'ENGINE')
    need(not os.path.lexists('/var/lib/n9e-upgrade/pending.json'),'PENDING')
    secure(DATA,True)
    if reverse:
        need(not (SAVE/'rolled-back').exists(),'ROLLBACK_USED')
        replaceable(expected)
        stamp=backup_guard()
    else:
        need(not os.path.lexists(SAVE),'ALREADY_STAGED')
        inventory(ROOT,OLD_SUM,True)
        replaceable(expected)
        need(shutil.disk_usage(ROOT).free>5*1024**3 and ROOT.stat().st_dev==SAVE.parent.stat().st_dev,'SPACE')
    check_images(source=True)
    import_needed(tags())
    snapshot,vpn=state_snapshot(reverse,reverse)
    if reverse:
        need(stamp==snapshot,'ROLLBACK_DRIFT')
    f,h=backup_file()
    inspect_archive(f,sums((HERE/'baseline.sha256').read_bytes()),True)
    binding=sha(json.dumps([OLD_SUM,snapshot,vpn[0] if vpn else None],sort_keys=True).encode())
    if not execute and signed(action).get('baseline')=='observe':
        permit(action,expected,'observe',h)
        print('OBSERVATION',binding,flush=True)
        raise Hold('REQUIRES_BOUND_TICKET')
    expires=permit(action,expected,binding,h)
    if execute:
        need(digest(f)==h and state_snapshot(reverse,reverse)==(snapshot,vpn),'BASELINE_CHANGED')
        consume(action,expires)
        transition(expected,reverse,snapshot,vpn,expires)

def fresh(action, expected, rows, execute):
    need(HERE==ROOT and not os.path.lexists(DATA) and not os.path.lexists(ROOT/'.env'),'EMPTY')
    need(not os.path.lexists(SAVE) and not os.path.lexists('/var/lib/n9e-upgrade/pending.json'),'PENDING')
    secure(DATA.parent,True)
    need(os.path.ismount(DATA.parent) and Path('/dev/net/tun').is_char_device(),'DATA_MOUNT_OR_TUN')
    if Path(ENGINE).is_file():
        need(not docker('ps','-aq').strip(),'EXISTING')
        # Loading an archive must not replace any pre-existing tag.
        need(not set(tags()).intersection(x['tag'] for x in table().values()),'NONEMPTY_TAGS')
    else:
        need(not any(os.path.lexists(x) for x in ('/var/run/docker.sock','/etc/systemd/system/n9e-engine.service',
             '/opt/n9e-engine','/var/lib/docker','/var/lib/containerd')) and
             not shutil.which('docker',path=ENV['PATH']),'UNKNOWN_ENGINE')
    h='none'
    if action=='restore':
        f,h=backup_file()
        inspect_archive(f,rows,False)
    expires=permit(action,expected,'empty',h)
    if not execute:
        return
    if action=='restore':
        need(digest(f)==h,'RECOVERY_DRIFT')
    consume(action,expires)
    shell('engine')
    need(not docker('ps','-aq').strip() and not set(tags()).intersection(x['tag'] for x in table().values()),'ENGINE_NOT_EMPTY')
    need(digest(ROOT/'images.tar.gz')==MIX,'ARCHIVE_CHANGED')
    docker('load','-i',str(ROOT/'images.tar.gz'),timeout=600)
    check_images()
    shell('draw')
    if action=='install':
        shell('prepare',str(DATA),'127.0.0.1')
        env_contract((ROOT/'.env').read_bytes())
        shell('manage','init')
    else:
        need(digest(f)==h and not os.path.lexists(DATA),'RECOVERY_DRIFT')
        cmd('/usr/bin/tar','--numeric-owner','-xzf',str(f),'-C','/',str(DATA).lstrip('/'),timeout=1800)
        cmd('/usr/bin/tar','-xzf',str(f),'.env')
        configuration()
        empty_state(False)
        shell('manage','start')
        shell('manage','check')
    state_snapshot(True)

def manage(args, expected):
    need(HERE==ROOT and args,'SCOPE')
    action=args[0]
    if SAVE.exists():
        secure(SAVE,True)
        need((SAVE/'committed').is_file() and not (SAVE/'reverting').exists(),'PENDING')
    need((len(args)==1 and action in ('start','stop','status','restart','check','vpn-check','draw')) or
         args==['backup','/var/lib/n9e-rc1/before.tar.gz'],'MANAGEMENT')
    configuration()
    if action in ('start','restart','check','vpn-check','draw','backup'):
        need(Path('/dev/net/tun').is_char_device(), 'TUN')
        check_images()
    if action=='draw':
        shell('draw')
        return
    if action=='backup':
        empty_state(True)
        secure(Path(args[1]).parent,True)
        need(not any(os.path.lexists(args[1]+x) for x in ('','.part','.sha256')),'BACKUP_EXISTS')
    if action in ('restart','backup'):
        before=running()
        assess(before,True)
        live_version(before)
    shell('manage',*args,limit=3600 if action=='backup' else 600)
    if action in ('start','restart','check','vpn-check','backup','status'):
        rows=running()
        assess(rows,True)
        live_version(rows)
        print('SERVICES_VERIFIED',len(rows))
        if action=='backup':
            f,_=backup_file()
            inspect_archive(f,sums((ROOT/'SHA256SUMS').read_bytes()),True)
    print('MANAGED',action,'OK',APP,VPN)

def dispatch(args):
    need(args,'USAGE')
    if args==['audit']:
        audit(HERE,digest(HERE/'SHA256SUMS'),(HERE/'.env').exists())
        print('INTEGRITY_ONLY NO_AUTHORIZATION')
        return
    expected=release_approval()
    need(os.geteuid()==0 and sys.platform=='linux' and platform.machine()=='x86_64','HOST')
    secure(HERE,True)
    installed=args[0]=='manage'
    rows=audit(HERE,expected,installed)
    for p in HERE.rglob('*'):
        secure(p,p.is_dir())
    secure(ROOT,True)
    lock=os.open(ROOT,os.O_RDONLY|os.O_DIRECTORY)
    try:
        fcntl.flock(lock,fcntl.LOCK_EX|fcntl.LOCK_NB)
        if installed:
            manage(args[1:],expected)
        else:
            need(len(args)==2 and args[0] in ('preflight','execute') and
                 args[1] in ('install','apply','rollback','restore'),'ACTION')
            action=args[1]
            # Check signature, expiry and immutable scope before querying the engine.
            ticket=signed(action)
            need(ticket.get('action')==action and ticket.get('manifest')==expected and
                 ticket.get('scope')=='N9E-RC1-40' and ticket.get('machine')==machine() and
                 ticket.get('root')==str(ROOT) and type(ticket.get('until')) is int and
                 ticket['until']>time.time() and ticket.get('archive')==archive_pin(),'SCOPE')
            need(not os.path.lexists(Path('/var/lib/n9e-rc1')/('used-'+digest(TRUST/(action+'.json')))), 'USED')
            execute=args[0]=='execute'
            if action in ('install','restore'):
                fresh(action,expected,rows,execute)
            else:
                gated_change(action,expected,execute)
            print('EXECUTION_VERIFIED' if execute else 'PREFLIGHT_ONLY')
    finally:
        os.close(lock)

if __name__=='__main__':
    os.umask(0o077)
    try:
        dispatch(sys.argv[1:])
    except Hold as h:
        sys.exit('HOLD '+str(h))
    except BaseException:
        sys.exit('HOLD UNEXPECTED')
