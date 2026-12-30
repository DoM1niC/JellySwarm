# Erzeugt Fälle für den Vergleich: cases.py <testdata> <ausgabe> <anzahl, 0 = Tabelle> <startwert> [missing: Felder weglassen]
import json,random,sys,os,copy,glob
D=sys.argv[1]; out=sys.argv[2]; nfuzz=int(sys.argv[3]); seed=int(sys.argv[4])
profiles=sorted(os.path.basename(f)[len('DeviceProfile-'):-5] for f in glob.glob(D+'/DeviceProfile-*.json'))
sources=sorted(os.path.basename(f)[len('MediaSourceInfo-'):-5] for f in glob.glob(D+'/MediaSourceInfo-*.json'))
P={p:json.load(open(f'{D}/DeviceProfile-{p}.json')) for p in profiles}
S={s:json.load(open(f'{D}/MediaSourceInfo-{s}.json')) for s in sources}
def preset(m,v,*k):
    for x in k: m.setdefault(x,v)
def pdef(m):
    m=copy.deepcopy(m)
    preset(m,8000000,'MaxStreamingBitrate','MaxStaticBitrate','MaxStaticMusicBitrate'); preset(m,128000,'MusicStreamingTranscodingBitrate')
    for k in ('CodecProfiles','ContainerProfiles','TranscodingProfiles'):
        for p in m.get(k) or []:
            for c in (p.get('Conditions') or [])+(p.get('ApplyConditions') or []): c.setdefault('IsRequired',True)
            if k=='TranscodingProfiles': p.setdefault('EnableAudioVbrEncoding',True)
    return m
def sdef(m):
    m=copy.deepcopy(m); preset(m,True,'SupportsTranscoding','SupportsDirectStream','SupportsDirectPlay','SupportsProbing'); return m
r=random.Random(seed)
cases=[]
if nfuzz==0:
    for p in profiles:
        for s in sources:
            n=len(S[s].get('MediaStreams') or [])
            V=[{}, {'a':1,'s':n-1,'extract':True,'start':1234567}, {'a':n-2,'s':n-1,'encode':'aac,mp3,ac3','ch':2,'max':1500000},
               {'s':n-1,'burn':True,'noacopy':True,'nopv':True,'langs':'ger,eng','mode':'Smart'}, {'novcopy':True,'max':500000,'nopa':True,'ulimit':4000000,'ch':6},
               {'kind':'audio','max':192000,'encode':'mp3,aac'}, {'nodp':True,'slimit':3000000,'encode':'aac,opus','langs':'eng','mode':'Always'}]
            for v in V: cases.append({'p':p,'s':s,'o':v})
C=r.choice
def maybe(q): return r.random()<q
codecs_v=['h264','hevc','av1','vp9','mpeg4','mpeg2video','vc1','H264']
codecs_a=['aac','ac3','eac3','dts','truehd','mp3','flac','opus','vorbis','alac','pcm_s16le','DTS']
codecs_s=['srt','subrip','ass','ssa','vtt','webvtt','pgssub','PGS','hdmv_pgs_subtitle','dvdsub','vobsub','dvb_subtitle','mov_text','microdvd','sup','ttml']
containers=['mkv','mp4','ts','mov,mp4,m4a,3gp','webm','avi','hls','m2ts','mpegts','mkv,webm','flac','mp3','ogg','dash','MKV','mpeg']
props={'AudioChannels':['2','6','8','1'],'AudioBitrate':['128000','320000','640000'],'AudioProfile':['LC','HE-AAC|HE-AACv2','DTS-HD MA','LC|HE'],'Width':['1920','1280','720','4096'],'Height':['1080','720','2160'],
 'Has64BitOffsets':['true'],'PacketLength':['188','192'],'VideoBitDepth':['8','10','12'],'VideoBitrate':['1000000','8000000','20000000'],'VideoFramerate':['30','60','23.976','25'],
 'VideoLevel':['41','51','120','153','4.1','30'],'VideoProfile':['high','high|main|baseline','high 10','main 10','Main'],'VideoTimestamp':['None','Zero','Valid'],'IsAnamorphic':['true','false','True'],
 'RefFrames':['4','16','1'],'NumAudioStreams':['1','2'],'NumVideoStreams':['1'],'IsSecondaryAudio':['true','false'],'VideoCodecTag':['hvc1','avc1','hev1|dvhe','dvh1'],'IsAvc':['true','false'],
 'IsInterlaced':['true','false'],'AudioSampleRate':['44100','48000','96000'],'AudioBitDepth':['16','24'],'VideoRangeType':['SDR','SDR|HDR10','HDR10|HLG|DOVIWithHDR10','DOVI|SDR','DOVIWithHDR10Plus|HDR10Plus'],'NumStreams':['32','3','4'],'VideoRotation':['0','0|180','90']}
text={'AudioProfile','VideoProfile','VideoCodecTag','VideoRangeType','VideoRotation'}
audioP=['AudioChannels','AudioBitrate','AudioProfile','IsSecondaryAudio','AudioSampleRate','AudioBitDepth']
def cond(k=None):
    if k is None: k=C(list(props))
    kinds=['Equals','NotEquals','EqualsAny'] if k in text else ['Equals','NotEquals','LessThanEqual','GreaterThanEqual','EqualsAny'] if maybe(.85) else ['EqualsAny']
    if k in('IsAnamorphic','IsSecondaryAudio','IsAvc','IsInterlaced','Has64BitOffsets','VideoTimestamp'): kinds=['Equals','NotEquals']
    v=C(props[k]) if maybe(.95) else C(['','abc','1.5'])
    kind=C(kinds)
    if kind!='EqualsAny' and maybe(.8): v=v.split('|')[0]
    return {'Condition':kind,'Property':k,'Value':v,'IsRequired':maybe(.5)}
def pick(l,q=.0): return None if maybe(q) else C(l)
def mutstream(s):
    t=s.get('Type')
    for _ in range(r.randint(0,3)):
        if t=='Video':
            k,v=C([('Codec',C(codecs_v)),('Profile',pick(['High','Main','Main 10','High 10','Constrained Baseline'],.1)),('Level',pick([40,41,51,150,153,-99],.1)),('Width',pick([640,1280,1920,3840],.1)),('Height',pick([360,720,1080,2160],.1)),
             ('Rotation',pick([0,90,180,-90],.1)),('BitDepth',pick([8,10,12],.1)),('BitRate',pick([500000,2000000,9000000,45000000],.1)),('AverageFrameRate',pick([23.976025,29.97003,59.94006,25,119.88],.1)),('RealFrameRate',pick([23.976025,1000,59.94006,50],.1)),
             ('IsInterlaced',maybe(.5)),('IsAnamorphic',pick([True,False],.2)),('IsAVC',pick([True,False],.2)),('CodecTag',pick(['avc1','hvc1','hev1','dvhe','dvh1'],.1)),('RefFrames',pick([1,4,16],.1)),('ColorTransfer',pick(['smpte2084','arib-std-b67','bt709'],.1)),
             ('ColorPrimaries',pick(['bt2020','bt709'],.1)),('ColorSpace',pick(['bt2020nc','bt709'],.1)),('PacketLength',pick([188,192],.2)),
             ('DV',C([(5,0),(7,6),(8,1),(8,4),(8,2),(8,6),(10,1),(10,4)])),('Hdr10PlusPresentFlag',C([True,False]))])
            if k=='DV': s.update(DvProfile=v[0],DvBlSignalCompatibilityId=v[1],RpuPresentFlag=1,BlPresentFlag=1,ElPresentFlag=C([0,1]))
            else: s[k]=v
        elif t=='Audio':
            k,v=C([('Codec',C(codecs_a)),('Channels',pick([1,2,6,8,3],.1)),('BitRate',pick([96000,192000,640000,1536000,4500000],.1)),('SampleRate',pick([44100,48000,96000,192000],.1)),('BitDepth',pick([16,24],.2)),('Profile',pick(['LC','HE-AAC','DTS-HD MA','DTS','Dolby Digital Plus + Dolby Atmos'],.2)),
             ('Language',pick(['eng','ger','jpn','und'],.2)),('IsDefault',maybe(.5)),('IsForced',maybe(.3)),('IsExternal',maybe(.3)),('IsOriginal',maybe(.5))])
            s[k]=v
        elif t=='Subtitle':
            k,v=C([('Codec',C(codecs_s)),('IsExternal',maybe(.5)),('SupportsExternalStream',maybe(.6)),('Language',pick(['eng','ger','jpn','und','fre'],.2)),('IsDefault',maybe(.5)),('IsForced',maybe(.5)),
             ('Path',pick(['/m/a.srt','/m/a.mks','http://h/x.vtt','https://h/x.srt','/m/a.sup'],.2)),('Title','x')])
            s[k]=v
    return s
def mutsource(s):
    st=[mutstream(x) for x in s.get('MediaStreams') or []]
    if st and maybe(.5):
        x=mutstream(copy.deepcopy(C(st))); 
        if x.get('Type') in('Audio','Subtitle'): x['Index']=len(st); st.append(x)
    if maybe(.3): st.append({'Type':'Subtitle','Index':len(st),'Codec':C(codecs_s),'Language':C(['eng','ger','und']),'IsExternal':maybe(.5),'SupportsExternalStream':maybe(.5)})
    if maybe(.1) and st: st.pop(r.randrange(len(st)))
    s['MediaStreams']=st
    for _ in range(r.randint(0,4)):
        k,v=C([('Container',C(containers)),('Protocol',C(['File','Http'])),('IsRemote',maybe(.7)),('IsInfiniteStream',maybe(.7)),('Bitrate',pick([400000,3000000,9000000,60000000],.2)),('RunTimeTicks',pick([1234567890,72000000000],.3)),
         ('VideoType',C(['VideoFile','Dvd','BluRay','Iso'])),('Timestamp',C(['None','Zero','Valid'])),('ETag','abc'),('LiveStreamId','live_1'),('Size',pick([123456789],.2)),('SupportsDirectPlay',maybe(.5)),('SupportsDirectStream',maybe(.5)),('SupportsTranscoding',maybe(.6)),
         ('DefaultAudioStreamIndex',C([1,2,3,None])),('DefaultSubtitleStreamIndex',C([2,3,-1,None])),('MediaAttachments',[{'Index':9}]),('UseMostCompatibleTranscodingProfile',True)])
        if v is None: s.pop(k,None)
        else: s[k]=v
    return s
def mutprofile(p):
    for _ in range(r.randint(0,4)):
        k=C(['cp','cp','cp','kp','tp','tp','tpc','sp','dp','max','drop'])
        if k=='cp':
            t=C(['Video','VideoAudio','Audio'])
            pool=audioP if t!='Video' else [x for x in props if x not in audioP]
            if maybe(.02): pool=list(props)
            x={'Type':t,'Conditions':[cond(C(pool)) for _ in range(r.randint(1,3))],'ApplyConditions':[cond(C(pool)) for _ in range(C([0,0,1]))]}
            if maybe(.7): x['Codec']=C(codecs_v if t=='Video' else codecs_a) if maybe(.8) else '-'+C(codecs_v+codecs_a)
            if maybe(.25): x['Container']=C(containers)
            if maybe(.15): x['SubContainer']=C(containers)
            p.setdefault('CodecProfiles',[]).insert(r.randint(0,len(p['CodecProfiles'] if p.get('CodecProfiles') else [])),x)
        elif k=='kp':
            x={'Type':C(['Video','Audio']),'Conditions':[cond(C(['NumAudioStreams','NumVideoStreams','NumStreams','Width','VideoBitrate','AudioChannels'] if maybe(.9) else list(props)))]}
            if maybe(.6): x['Container']=C(containers)
            p.setdefault('ContainerProfiles',[]).append(x)
        elif k in('tp','tpc') and p.get('TranscodingProfiles'):
            t=C(p['TranscodingProfiles'])
            if k=='tpc': t.setdefault('Conditions',[]).append(cond(C(['Width','VideoBitrate','VideoLevel','VideoProfile','AudioChannels','VideoFramerate','VideoRangeType','RefFrames','AudioBitrate','AudioSampleRate','IsAnamorphic','VideoBitDepth'])))
            else:
                a,b=C([('Protocol',C(['hls','http'])),('Container',C(['ts','mp4','mkv','webm','mp3','aac'])),('MaxAudioChannels',C(['2','6','8','','x'])),('MinSegments',C([0,1,2])),('SegmentLength',C([0,3,6])),('BreakOnNonKeyFrames',maybe(.5)),('CopyTimestamps',maybe(.5)),
                  ('EnableSubtitlesInManifest',maybe(.5)),('EstimateContentLength',maybe(.5)),('EnableMpegtsM2TsMode',maybe(.5)),('TranscodeSeekInfo',C(['Auto','Bytes'])),('EnableAudioVbrEncoding',maybe(.5)),('Context',C(['Streaming','Static'])),
                  ('AudioCodec',C(['aac','ac3,aac','mp3','opus,aac','','aac,mp3,ac3','dts,aac'])),('VideoCodec',C(['h264','hevc,h264','vp9','av1,hevc','','H264'])),('Type',C(['Video','Audio']))])
                t[a]=b
        elif k=='sp':
            x={'Format':C(codecs_s),'Method':C(['Encode','Embed','External','Hls','Drop'])}
            if maybe(.2): x['Container']=C(['mks','mkv','mp4','ts'])
            if maybe(.2): x['Language']=C(['eng','ger','eng,ger'])
            p.setdefault('SubtitleProfiles',[]).insert(0,x)
        elif k=='dp':
            x={'Type':C(['Video','Audio']),'Container':C(containers+['-mkv,ts',''])}
            if maybe(.7): x['VideoCodec']=C(['h264','hevc,h264','-h264','vp9,av1'])
            if maybe(.7): x['AudioCodec']=C(['aac','aac,ac3','-dts','opus,vorbis','mp3,flac'])
            p.setdefault('DirectPlayProfiles',[]).append(x)
        elif k=='max': p[C(['MaxStreamingBitrate','MaxStaticBitrate','MaxStaticMusicBitrate','MusicStreamingTranscodingBitrate'])]=C([200000,2000000,20000000,None])
        elif k=='drop' and p.get('DirectPlayProfiles'): p['DirectPlayProfiles'].pop(r.randrange(len(p['DirectPlayProfiles'])))
    return p
for _ in range(nfuzz):
    p=mutprofile(pdef(P[C(profiles)])); s=mutsource(sdef(S[C(sources)])); n=len(s['MediaStreams'])
    if len(sys.argv)>5:
        def objs(x):
            if isinstance(x,dict):
                yield x
                for v in x.values(): yield from objs(v)
            elif isinstance(x,list):
                for v in x: yield from objs(v)
        for x in [*objs(p),*objs(s)]:
            for k in [k for k,v in x.items() if v=='' or v is None]: x.pop(k)
        for root in (p,s):
            l=[x for x in objs(root) if x]
            for _ in range(r.randint(1,6)):
                x=C(l)
                if x:
                    k=C(list(x))
                    x.pop(k)
        n=len(s.get('MediaStreams') or [])
    o={}
    def put(k,q,v):
        if maybe(q): o[k]=v
    put('a',.3,r.randint(-1,n)); put('s',.4,r.randint(-1,n)); put('max',.4,C([128000,600000,2000000,8000000,40000000])); put('ch',.3,C([1,2,6,8]))
    for k in('noacopy','novcopy','nodp','nods','notc','burn','nopa','nopv','nopr','force','local','extract','other','pda'): put(k,.15 if k!='extract' else .5,True)
    for k in('ds','fdp','fds','static'): put(k,.06,True)
    put('kind',.25,C(['audio','tv'])); put('encode',.7,C(['aac','aac,mp3,ac3','opus,aac','ac3,eac3,dts','mp3'])); put('start',.3,C([0,1234567,99999999999])); put('ulimit',.15,C([0,1000000])); put('slimit',.15,C([700000,5000000])); put('atb',.1,C([64000,256000]))
    put('langs',.7,C(['eng','ger','ger,eng','jpn,und','fre'])); put('mode',.8,C(['Default','Always','OnlyForced','None','Smart'])); put('alang',.6,C(['eng','ger','jpn']))
    cases.append({'p':p,'s':s,'o':o})
with open(out,'w') as f:
    for c in cases: f.write(json.dumps(c,separators=(',',':'),ensure_ascii=False)+'\n')
print(len(cases))
