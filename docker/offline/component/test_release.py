import unittest
import release as r

APP='80972cfe6de8520be63c9d145aacfb156bbb537d'
VPN='978f27630e6180d75b996331bdd8ddf3255b225f'

class Release(unittest.TestCase):
    def test_application_wire_version(self):
        r.app_version(APP.encode())
        for v in [VPN, APP[:8], 'x'+APP, APP+'-bad', '']:
            with self.assertRaises(r.Hold):
                r.app_version(v.encode())

    def test_only_fresh_control(self):
        ok={'status':{'enabled':True,'configured':True,'state':'unpaired'}}
        r.unpaired(ok)
        for field, value in [('siteAccess',{}),('siteId','x'),('enabled',1),
                             ('state','connected'),('state','disabled'),('gvaOrigin','x')]:
            with self.subTest(field=field), self.assertRaises(r.Hold):
                r.unpaired({'status':dict(ok['status'], **{field:value})})

    def test_target_collision(self):
        d = r.table()['site-vpn']
        self.assertTrue(r.import_needed({}))
        self.assertFalse(r.import_needed({d['tag']:d['id']}))
        with self.assertRaises(r.Hold):
            r.import_needed({d['tag']:r.table()['original-vpn']['id']})

    def test_no_approval_no_action(self):
        from unittest.mock import patch
        with patch.object(r,'signed',side_effect=r.Hold('NO_APPROVAL')), patch.object(r,'docker') as d:
            with self.assertRaisesRegex(r.Hold,'NO_APPROVAL'):
                r.dispatch(['preflight','apply'])
            d.assert_not_called()

import io
import json
import tarfile
import tempfile
from pathlib import Path
from unittest.mock import patch

def synthetic_env():
    return ('DATA='+str(r.DATA)+'\nBUILD=80972cfe\nLISTEN=127.0.0.1\n'+
            ''.join(k+'='+'0'*48+'\n' for k in ('PG_ADMIN','PG_APP','REDIS_PASS'))).encode()

def fixture(target=False):
    t=r.table()
    rows={}
    for i,k in enumerate(('app','db','collector','web','redis','prometheus','site-vpn')):
        d=t['original-vpn' if k==r.SERVICE and not target else k]
        mounts=[dict(Type=a,Source=b,Destination=c,RW=w) for a,b,c,w in r.mounts_for(k)]
        rows[k]=[str(i+1 if not target or k!=r.SERVICE else 9)*64,d['tag'],d['id'],'running',
                 'none' if k in ('collector','web') else 'healthy','0',mounts]
    return rows

class State(unittest.TestCase):
    def test_no_other_services(self):
        records=[]
        with patch.object(r,'cmd',side_effect=lambda *a,**kw:records.append(a)):
            r.compose_vpn()
        self.assertEqual(len(records),1)
        self.assertEqual(records[0][-1],'site-vpn')
        for arg in ('--no-deps','--no-build','--pull','never','--force-recreate'):
            self.assertIn(arg,records[0])
        self.assertNotIn('down',records[0])

    def test_stage_is_bound(self):
        ticket=dict(action='apply',manifest='a',machine='test',root=str(r.ROOT),
                    baseline='b',backup='c',archive='d',scope='N9E-RC1-40',until=4102444800)
        for field in [None,*ticket]:
            changed=ticket.copy()
            if field:
                changed[field]=0 if field=='until' else 'wrong'
            with self.subTest(field=field),patch.object(r,'signed',return_value=changed),patch.object(
                    r,'machine',return_value='test'),patch.object(r,'archive_pin',return_value='d'):
                if field:
                    with self.assertRaises(r.Hold):
                        r.permit('apply','a','b','c')
                else:
                    self.assertEqual(r.permit('apply','a','b','c'),4102444800)

    def test_duplicate_ticket_key(self):
        with self.assertRaises(r.Hold):
            r.parse('{"action":"apply","action":"rollback"}')

    def test_env_drift(self):
        raw=synthetic_env()
        r.env_contract(raw)
        for bad in (raw+b'EXTRA=1',raw.replace(b'80972cfe',b'978f2763'),raw.replace(b'127.0.0.1',b'0.0.0.0')):
            with self.assertRaises(r.Hold):
                r.env_contract(bad)

    def test_scope(self):
        expected=r.assess(fixture(),False)
        self.assertEqual(expected,r.assess(fixture(True),True))
        for field in (1,2,3,4):
            for name in fixture():
                state=fixture()
                state[name][field]='unexpected'
                with self.subTest(field=field,service=name),self.assertRaises(r.Hold):
                    r.assess(state,False)
        for name in fixture():
            state=fixture()
            state[name][-1][0]['Source']='/wrong'
            with self.assertRaises(r.Hold):
                r.assess(state,False)
        for field in (0,5):
            state=fixture()
            state['app'][field]='f'*64 if field==0 else '1'
            self.assertNotEqual(expected,r.assess(state,False))
        with self.assertRaises(r.Hold):
            r.assess(fixture(True),False)

    def test_restore_gate(self):
        cfg={n:b'base' for n in ('compose.yaml','nginx.conf','prometheus.yml','db-init.sh')}
        cfg['VERSION']=b'c'*40+b'\n'
        expected={k:r.sha(v) for k,v in cfg.items()}
        cfg['.env']=synthetic_env()
        prefix=str(r.DATA).lstrip('/')
        for name in ('','/vpn-run','/vpn-state','/config'):
            cfg[prefix+name]=None
        for name in ('.initialized','config/config.toml','config/collector.toml','config/redis.conf'):
            cfg[prefix+'/'+name]=b'x'
        for key in (None,'VERSION','compose.yaml','../escape','link',prefix+'/vpn-state/credentials.json'):
            with self.subTest(field=key),tempfile.TemporaryDirectory() as d:
                path=Path(d)/'test.tgz'
                files=cfg.copy()
                if key:
                    files[key]=b'wrong'
                with tarfile.open(path,'w:gz') as tar:
                    for n,b in files.items():
                        info=tarfile.TarInfo(n)
                        if b is None:
                            info.type=tarfile.DIRTYPE
                        elif n=='link':
                            info.type=tarfile.SYMTYPE
                            info.linkname='elsewhere'
                        else:
                            info.size=len(b)
                        tar.addfile(info,io.BytesIO(b or b''))
                if key:
                    with self.assertRaises(r.Hold):
                        r.inspect_archive(path,expected,False)
                else:
                    r.inspect_archive(path,expected,False)

    def test_block_material(self):
        with tempfile.TemporaryDirectory() as d, patch.object(r,'DATA',Path(d)), patch.object(r,'secure'):
            for name in ('vpn-state','vpn-run'):
                (Path(d)/name).mkdir(mode=0o700)
            r.empty_state(False)
            for name in ('credentials.json','enabled.json','client-key.pem','extra'):
                p=Path(d)/'vpn-state'/name
                p.touch()
                with self.assertRaises(r.Hold):
                    r.empty_state(False)
                p.unlink()

class Transaction(unittest.TestCase):
    """Exercise real hashing, independent copies, switch and explicit recovery; no engine."""
    def setUp(self):
        tmp=tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        home=Path(tmp.name)
        cur,src,save=[home/x for x in ('active','new','backup')]
        self.cur=cur
        self.src=src
        self.save=save
        old={'VERSION':APP.encode(),'compose.yaml':b'old','manage.sh':b'old-script','nginx.conf':b'keep',
             'runtime/rpms/example':b'same'}
        def stage(place,files):
            for name,b in files.items():
                (place/name).parent.mkdir(exist_ok=True,parents=True)
                (place/name).write_bytes(b)
            sums=''.join(r.sha(b)+'  ./'+name+'\n' for name,b in files.items()).encode()
            (place/'SHA256SUMS').write_bytes(sums)
            return sums
        before=stage(cur,old)
        (cur/'.env').write_bytes(synthetic_env())
        self.anchor=r.sha(before)
        self.nginx=(cur/'nginx.conf').stat().st_ino
        self.env=(cur/'.env').stat().st_ino
        payload=b'only-connector'
        after={**old,'VERSION':b'c'*40,'compose.yaml':b'new','manage.sh':b'new-script',
               'site-vpn-only.tar.gz':payload,'baseline.sha256':before}
        self.expected=r.sha(stage(src,after))
        self.records=[]
        self.fail=False
        self.paired=False
        self.loaded=False
        index=r.table()
        def engine(*a,**kw):
            self.records.append(a[0])
            if a[0]=='load':
                self.assertEqual(a[2],str(src/'site-vpn-only.tar.gz'))
                self.loaded=True
            elif a[0]=='stop':
                self.assertEqual(a[1],'--timeout=-1')
                self.assertEqual(a[-1],self.rows[r.SERVICE][0])
                self.rows[r.SERVICE][3]='exited'
            elif a[0]=='wait':
                return b'0'
            else:
                raise AssertionError(a[0])
        def switch():
            self.records.append('compose')
            if self.fail:
                raise r.Hold('START')
            target=(cur/'compose.yaml').read_bytes()==b'new'
            self.rows[r.SERVICE]=fixture(target)[r.SERVICE]
            if not target:
                self.rows[r.SERVICE][0]='e'*64
        def empty(active):
            r.need(not self.paired,'PAIR_STATE')
        patcher=patch.multiple(r, ROOT=cur,HERE=src,SAVE=save,OLD_SUM=self.anchor,PATCH=r.sha(payload),
                secure=lambda *a:None, configuration=lambda:'same', table=lambda:index,
                tags=lambda:{}, docker=engine, check_images=lambda **kw:None,
                live_version=lambda rows:None,empty_state=empty, running=lambda:json.loads(json.dumps(self.rows)),
                compose_vpn=switch)
        patcher.start()
        self.rows=fixture()
        self.addCleanup(patcher.stop)

    def apply(self):
        stamp,vpn=r.state_snapshot(False)
        r.transition(self.expected,False,stamp,vpn,4102444800)

    def reverse(self):
        stamp,vpn=r.state_snapshot(True,True)
        r.transition(self.expected,True,stamp,vpn,4102444800)

    def test_switch_and_manual_recovery(self):
        self.apply()
        self.assertEqual(self.records,['load','stop','wait','compose'])
        self.assertEqual((self.cur/'compose.yaml').read_bytes(),b'new')
        self.assertEqual((self.cur/'nginx.conf').stat().st_ino,self.nginx)
        self.assertEqual((self.cur/'.env').stat().st_ino,self.env)
        r.inventory(self.cur,self.expected,True)
        self.reverse()
        self.assertEqual(self.records.count('load'),1)
        r.inventory(self.cur,self.anchor,True)
        self.assertEqual((self.cur/'compose.yaml').read_bytes(),b'old')

    def test_failed_start_stays_held(self):
        self.fail=True
        with self.assertRaisesRegex(r.Hold,'START'):
            self.apply()
        self.assertEqual(self.records.count('compose'),1)
        self.assertEqual((self.cur/'compose.yaml').read_bytes(),b'new')
        self.fail=False
        self.reverse()
        r.inventory(self.cur,self.anchor,True)

    def test_never_revert_paired(self):
        self.apply()
        self.paired=True
        with self.assertRaisesRegex(r.Hold,'PAIR_STATE'):
            self.reverse()
        self.assertEqual(self.records.count('compose'),1)

    def test_preservation_rejects_drift(self):
        (self.cur/'compose.yaml').write_text('unknown')
        with self.assertRaises(r.Hold):
            self.apply()
        self.assertFalse(self.records)

    def test_unknown_mixed_state(self):
        self.apply()
        (self.cur/'manage.sh').write_text('drift')
        with self.assertRaises(r.Hold):
            r.replaceable(self.expected)

    def test_parked_delta_changed(self):
        (self.src/'site-vpn-only.tar.gz').write_text('drift')
        with self.assertRaisesRegex(r.Hold,'DELTA'):
            self.apply()
        self.assertFalse(self.records)


class Fresh(unittest.TestCase):
    def stage(self, action, execute, mode='ok'):
        from contextlib import ExitStack
        with ExitStack() as stack:
            home=Path(stack.enter_context(tempfile.TemporaryDirectory()))
            root=home/'bundle'
            root.mkdir()
            if mode=='wrong-root':
                (root/'.env').touch()
            before=home/'test.tgz'
            before.write_bytes(b'fixture')
            (root/'images.tar.gz').write_bytes(b'fixture')
            engine=home/'docker'
            engine.touch()
            records=self.records=[]
            def docker(*args,**kw):
                records.append(args[0])
                return b''
            def shell(name,*args):
                records.append(name+' '+str(args[0] if args else ''))
                if name=='prepare':
                    (root/'.env').write_bytes(synthetic_env())
            def permit(*args):
                if mode=='unsigned':
                    raise r.Hold('NO_APPROVAL')
                return 4102444800
            def archive(*args):
                if mode=='wrong-version':
                    raise r.Hold('ARCHIVE_VERSION')
            stack.enter_context(patch.multiple(r,ROOT=root,HERE=root,SAVE=home/'previous',DATA=home/'empty',
                secure=lambda *a:None,ENGINE=str(engine), MIX=r.digest(before),docker=docker,cmd=lambda *a,**kw:records.append('tar'),
                shell=shell,backup_file=lambda:(before,r.digest(before)),inspect_archive=archive,permit=permit,
                consume=lambda *a:records.append('consume'),table=lambda:{},tags=lambda:{},
                configuration=lambda:None,empty_state=lambda active:None,
                check_images=lambda:records.append('images'),state_snapshot=lambda t:records.append('post')))
            stack.enter_context(patch.object(r.os.path,'ismount',return_value=True))
            stack.enter_context(patch.object(Path,'is_char_device',return_value=True))
            stack.enter_context(patch.object(r.os.path,'lexists',side_effect=lambda p:Path(p).is_relative_to(home) and Path(p).exists()))
            r.fresh(action,'manifest',{},execute)

    def test_fresh_stops_before_writes(self):
        for a in ('install','restore'):
            self.stage(a,False)
            self.assertEqual(self.records,['ps'])

    def test_wrong_or_missing_never_import(self):
        for mode in ('unsigned','wrong-version','wrong-root'):
            with self.subTest(mode=mode),self.assertRaises(r.Hold):
                self.stage('restore',True,mode)
            self.assertTrue(set(self.records)<= {'ps'})

    def test_install_sequence(self):
        self.stage('install',True)
        self.assertEqual(self.records[:7],['ps','consume','engine ','ps','load','images','draw '])
        self.assertTrue(self.records[7].startswith('prepare '))
        self.assertEqual(self.records[8:],['manage init','post'])

    def test_restore_sequence(self):
        self.stage('restore',True)
        self.assertEqual(self.records,['ps','consume','engine ','ps','load','images','draw ',
                                      'tar','tar','manage start','manage check','post'])

if __name__=='__main__':
    unittest.main(verbosity=2)
