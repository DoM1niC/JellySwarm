#!/bin/bash
# Lässt einen echten Jellyfin 12.4 die Aufrufe schreiben, mit denen TestOriginal die eigenen vergleicht. Läuft IM Wegwerf-Container:
#   docker run -i --rm --memory 2g --cpus 4 --network none --device /dev/dri --entrypoint bash jellyfin/jellyfin:12.4 -s < erzeugen.sh > original.tgz
# Ergebnis je Fall: Einstellungen, Adresse, Status, Protokollname, Protokoll bzw. Playlist. Ausgabe auf stdout ist ein tar.gz.
# Mit dem Zusatz „bilder“ (… -s bilder < erzeugen.sh > bilder.tgz) nur die Aufrufe für Vorschaubilder, die TestOriginalFrames vergleicht.
exec 3>&1 1>&2
MODUS=${1:-}
set -uo pipefail
F=/usr/lib/jellyfin-ffmpeg/ffmpeg; M=/medien; O=/aus; B=http://127.0.0.1:8096; UA='Pruefer/1.0'
mkdir -p $M/{Filme,Musik} $O /config /cache; cd /tmp
export JELLYFIN_CONFIG_DIR=/config JELLYFIN_DATA_DIR=/config/data JELLYFIN_CACHE_DIR=/cache JELLYFIN_LOG_DIR=/config/log

printf '1\n00:00:01,000 --> 00:00:04,000\nHallo Welt\n\n2\n00:00:05,000 --> 00:00:08,000\nZweite Zeile\n' > u.srt
$F -v error -y -i u.srt u.ass
perl -e '
sub s1 { my ($t,$ty,$d)=@_; print "PG",pack("NNCn",$t*90000,0,$ty,length $d),$d }
binmode STDOUT;
my $r=join("",map { chr(0).chr(0xC0|(200>>8)).chr(200).chr(1).chr(0).chr(0) } 1..40);
s1(1,0x16,pack("nnCnCCCC",1920,1080,0x10,0,0x80,0,0,1).pack("nCCnn",0,0,0,800,900));
s1(1,0x17,pack("CCnnnn",1,0,800,900,200,40));
s1(1,0x14,pack("CCCCCCC",0,0,1,235,128,128,255));
s1(1,0x15,pack("nCC",0,0,0xC0).substr(pack("N",4+length $r),1).pack("nn",200,40).$r);
s1(1,0x80,"");
s1(6,0x16,pack("nnCnCCCC",1920,1080,0x10,1,0,0,0,0)); s1(6,0x17,pack("CCnnnn",1,0,800,900,200,40)); s1(6,0x80,"");
' > u.sup
C="-nostdin -v error -y"
$F $C -f lavfi -i "testsrc2=s=1920x1080:r=24000/1001:d=12" -f lavfi -i "sine=440:d=12" -i u.srt -i u.ass -f sup -i u.sup -map 0 -map 1 -map 2 -map 3 -map 4 \
  -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 48 -b:v 6M -minrate 6M -x264-params nal-hrd=cbr:bufsize=6000 -c:a aac -ac 6 -c:s:0 srt -c:s:1 ass -c:s:2 copy \
  -metadata:s:s:0 language=ger -metadata:s:s:1 language=eng "$M/Filme/Sdr (2001).mkv"
$F $C -f lavfi -i "testsrc2=s=2560x1440:r=24:d=12" -f lavfi -i "sine=440:d=12" -i u.srt -f sup -i u.sup -map 0 -map 1 -map 2 -map 3 -vf "format=yuv420p10le,setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv" -c:v libx265 -preset ultrafast -g 48 \
  -x265-params "log-level=error:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:range=limited:hdr10=1:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400" \
  -color_primaries bt2020 -color_trc smpte2084 -colorspace bt2020nc -c:a ac3 -ac 6 -c:s:0 srt -c:s:1 copy "$M/Filme/Hdr (2002).mkv"
$F $C -f lavfi -i "testsrc2=s=1280x720:r=50:d=12" -f lavfi -i "sine=440:d=12" -vf "format=yuv420p10le,setparams=color_primaries=bt2020:color_trc=arib-std-b67:colorspace=bt2020nc:range=tv" \
  -c:v libx265 -preset ultrafast -x265-params log-level=error -c:a eac3 -ac 6 "$M/Filme/Hlg (2005).mp4"
$F $C -f lavfi -i "testsrc2=s=720x576:r=25:d=12" -f lavfi -i "sine=440:d=12" -vf "tinterlace=interleave_top,fieldorder=tff" -c:v mpeg2video -flags +ildct+ilme -b:v 4M -c:a mp2 "$M/Filme/Alt (2003).ts"
$F $C -f lavfi -i "testsrc2=s=1920x1080:r=30:d=12" -f lavfi -i "sine=440:d=12" -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 60 -c:a aac -ac 2 t.mp4
$F $C -display_rotation 90 -i t.mp4 -c copy "$M/Filme/Dreh (2004).mp4"
$F $C -f lavfi -i "sine=330:d=12:r=96000" -ac 6 -metadata title=Lied -metadata album=Album -metadata artist=Wer "$M/Musik/lied.flac"

cp u.srt "$M/Filme/Alt (2003).de.srt"
[ "$MODUS" != bilder ] || $F $C -f lavfi -i "testsrc2=s=720x576:r=25:d=12" -vf setsar=64/45 -c:v libx264 -preset ultrafast -pix_fmt yuv420p "$M/Filme/Breit (2006).mkv"
$F -hide_banner -version | head -1 > $O/version
for l in encoders decoders filters; do $F -hide_banner -$l 2>/dev/null | awk 'NF>1 {print $2}' > $O/$l; done
$F -hide_banner -hwaccels 2>/dev/null | tail -n +2 > $O/hwaccels
uname -r > $O/kernel

# Der Treiber steht in der Datei treiber; ein anderer als der echte wird nur auf die beiden Fragen beim Start vorgetäuscht.
mkdir -p w; ln -sf ${F%mpeg}probe w/ffprobe
cat > w/ffmpeg <<'E'
#!/bin/bash
t=$(cat /tmp/treiber)
if [ "$t" != echt ] && [[ "$*" == "-v verbose -hide_banner -init_hw_device "* ]]; then echo "Driver version: $t driver" >&2; exit 1; fi
if [[ "${!#}" == *%08d.jpg ]]; then # Vorschaubilder nur mitschreiben
  d=/aus/bilder/$(cat /tmp/fall); mkdir -p "$d"; printf '%s\n' "$@" > "$d/aufruf$(ls "$d" | wc -l)"; exit 1
fi
exec /usr/lib/jellyfin-ffmpeg/ffmpeg "$@"
E
chmod +x w/ffmpeg
# Während des Starts antwortet eine Ersatzseite auf alles, daher auf eine echte Antwort warten.
server() { # treiber
  echo "$1" > treiber; [ -z "${PID:-}" ] || { kill $PID; wait $PID; }
  /jellyfin/jellyfin --ffmpeg /tmp/w/ffmpeg > server.log 2>&1 & PID=$!
  for i in $(seq 120); do curl -fs -o /dev/null $B/Branding/Configuration 2>/dev/null && break; sleep 1; done; sleep 2
}
server echt
A='MediaBrowser Client="t", Device="t", DeviceId="t", Version="1"'
post() { curl -s -H "Authorization: $A" -H 'Content-Type: application/json' -X POST "$B$1" -d "$2"; }
get() { curl -s -H "Authorization: $A" "$B$1"; }
post /Startup/Configuration '{"UICulture":"en-US","MetadataCountryCode":"US","PreferredMetadataLanguage":"en"}'
get /Startup/User; post /Startup/User '{"Name":"pruefer","Password":"nur-hier"}'
post /Startup/Complete ''
T=$(post /Users/AuthenticateByName '{"Username":"pruefer","Pw":"nur-hier"}' | sed -E 's/.*"AccessToken":"([^"]*)".*/\1/')
A="$A, Token=\"$T\""
lib() { post "/Library/VirtualFolders?name=$1&collectionType=$2&refreshLibrary=true" "{\"LibraryOptions\":{\"PathInfos\":[{\"Path\":\"$M/$1\"}],\"EnableTrickplayImageExtraction\":$([ "$MODUS" = bilder ] && echo true || echo false),\"ExtractChapterImagesDuringLibraryScan\":false}}"; }
lib Filme movies; lib Musik music
for i in $(seq 60); do n=$(get "/Items?Recursive=true&IncludeItemTypes=Movie,Audio" | grep -o '"Id":"' | wc -l); [ "$n" -ge 6 ] && break; ((i % 10)) || post /Library/Refresh ''; sleep 1; done
sleep 5
id() { get "/Items?Recursive=true&IncludeItemTypes=$2&SearchTerm=$1" | sed -E 's/.*"Items":\[\{[^}]*"Id":"([0-9a-f]{32})".*/\1/'; }
SDR=$(id Sdr Movie); HDR=$(id Hdr Movie); HLG=$(id Hlg Movie); ALT=$(id Alt Movie); DREH=$(id Dreh Movie); LIED=$(id Lied Audio)
echo "$SDR $HDR $ALT $DREH $LIED"
for x in "$SDR" "$HDR" "$HLG" "$ALT" "$DREH" "$LIED"; do [[ $x =~ ^[0-9a-f]{32}$ ]] || { get "/Items?Recursive=true" | head -c 3000; tail -40 server.log; exit 3; }; done
STD=$(get /System/Configuration/encoding)
conf() { J=$STD; for kv in "$@"; do J=$(sed -E "s|\"${kv%%=*}\":(\"[^\"]*\"\|\[[^]]*\]\|[^,}]*)|\"${kv%%=*}\":${kv#*=}|" <<<"$J"); done; post /System/Configuration/encoding "$J"; }

if [ "$MODUS" = bilder ]; then
  for x in $(get /ScheduledTasks | grep -oE '"Id":"[0-9a-f]{32}"' | cut -d'"' -f4 | sort -u); do get "/ScheduledTasks/$x" | grep -q '"Key":"RefreshTrickplayImages"}$' && AUFGABE=$x; done
  echo "Aufgabe: ${AUFGABE:?}"
  SYS=$(get /System/Configuration); breite=320
  bilder() { # name nurSchlüsselbilder
    local d=$O/bilder/$1; mkdir -p "$d"; echo "$1" > fall; cp treiber "$d/"; echo "$J" > "$d/encoding.json"
    grep -oE 'VAAPI device .*' server.log | sort -u > "$d/geraet"
    breite=$((breite-2)) # eine neue Breite je Fall, sonst gilt die Vorschau als vorhanden
    echo $breite > "$d/breite"
    post /System/Configuration "$(sed -E "s/\"EnableHwAcceleration\":false/\"EnableHwAcceleration\":true/; s/\"EnableHwEncoding\":false/\"EnableHwEncoding\":true/; s/\"EnableKeyFrameOnlyExtraction\":[a-z]*/\"EnableKeyFrameOnlyExtraction\":$2/; s/\"Interval\":[0-9]*/\"Interval\":2000/; s/\"WidthResolutions\":\[[^]]*\]/\"WidthResolutions\":[$breite]/" <<<"$SYS")"
    post "/ScheduledTasks/Running/$AUFGABE" ''
    for i in $(seq 60); do sleep 1; get "/ScheduledTasks/$AUFGABE" | grep -q '"State":"Idle"' && break; done
    echo "$1: $(ls "$d" | grep -c aufruf)"
  }
  ALLE='["h264","hevc","mpeg2video","vc1","vp8","vp9","av1"]'
  satz() { bilder "$1" false; bilder "$1-schluessel" true; }
  hw() { conf HardwareAccelerationType="\"$1\"" EnableTonemapping=true HardwareDecodingCodecs="$ALLE" "${@:2}"; }
  hw nvenc; satz nvenc
  hw qsv; satz qsv; hw qsv PreferSystemNativeHwDecoder=false EnableHardwareEncoding=false; satz qsvdec
  hw vaapi; satz vaapi # den Treiber fragt der Server nur beim Start ab, und nur mit vaapi
  server echt; satz vaapi-echt
  server "Intel iHD"; satz vaapi-iHD; hw vaapi EnableVppTonemapping=true DeinterlaceDoubleRate=true; bilder vaapi-iHD-vpp false; hw qsv EnableVppTonemapping=true; satz qsv-iHD
  hw vaapi; server "Intel i965"; bilder vaapi-i965 false
  hw v4l2m2m; bilder v4l2 false
  for x in $(get "/Items?Recursive=true&IncludeItemTypes=Movie" | grep -oE '"Id":"[0-9a-f]{32}"' | cut -d'"' -f4); do get "/Items/$x/PlaybackInfo" > $O/quelle-$x.json; done
  tail -5 server.log | cut -c1-300; tar -C $O -czf - . >&3; exit
fi

nr=0
fall() { # name adresse
  nr=$((nr+1)); local d=$O/$(printf %03d $nr)-$1; mkdir -p "$d"; local ps=ps$nr
  local u="$2&DeviceId=geraet&PlaySessionId=$ps"
  cat treiber > "$d/treiber"; grep -oE 'VAAPI device .*' server.log | sort -u > "$d/geraet"; [ "$1" = "${1#vaapi}" ] && rm "$d/geraet"
  echo "$J" > "$d/encoding.json"; echo "$u" > "$d/url"
  rm -f /config/log/FFmpeg.*
  curl -s -m 20 -A "$UA" -H "Authorization: $A" -w '%{http_code} %{content_type}' -o "$d/antwort" "$B$u" > "$d/status"
  local l=$(ls -t /config/log/FFmpeg.* 2>/dev/null | head -1)
  if [ -n "$l" ]; then basename "$l" > "$d/protokollname"; head -c 200000 "$l" > "$d/protokoll"; rm -f "$d/antwort"
  else sed -i "s/$T/TOKEN/g" "$d/antwort"; head -c 60000 "$d/antwort" > "$d/a"; mv "$d/a" "$d/antwort"; fi
  curl -s -H "Authorization: $A" -X DELETE "$B/Videos/ActiveEncodings?deviceId=geraet&playSessionId=$ps"
}
hls() { # name item segment ticks zusatz
  fall "$1" "/Videos/$2/hls1/main/$3?MediaSourceId=$2&VideoCodec=h264&AudioCodec=aac&VideoBitrate=5000000&AudioBitrate=192000&MaxFramerate=60&SegmentContainer=${3##*.}&MinSegments=1&TranscodingMaxAudioChannels=2&RequireAvc=false&h264-profile=high,main,baseline&h264-level=51&h264-rangetype=SDR&h264-deinterlace=true&TranscodeReasons=VideoCodecNotSupported&runtimeTicks=$4&actualSegmentLengthTicks=30000000$5"
}
NC='&AllowVideoStreamCopy=false'
satz() { # name: alles, was von der Hardware abhängt
  hls $1-sdr $SDR 0.ts 0 "$NC"
  hls $1-sdr-klein $SDR 1.ts 30000000 "$NC&MaxWidth=1280"
  hls $1-sdr-text $SDR 0.ts 0 "$NC&SubtitleStreamIndex=2&SubtitleMethod=Encode"
  hls $1-sdr-ass $SDR 1.ts 30000000 "$NC&SubtitleStreamIndex=3&SubtitleMethod=Encode&MaxWidth=1280"
  hls $1-sdr-bild $SDR 0.ts 0 "$NC&SubtitleStreamIndex=4&SubtitleMethod=Encode"
  hls $1-hdr $HDR 0.ts 0 ""
  hls $1-hdr-klein $HDR 1.mp4 30000000 "&MaxWidth=1920&MaxHeight=1080"
  hls $1-hdr-text $HDR 0.ts 0 "&SubtitleStreamIndex=2&SubtitleMethod=Encode"
  hls $1-hdr-bild $HDR 0.ts 0 "&SubtitleStreamIndex=3&SubtitleMethod=Encode&MaxWidth=1920"
  hls $1-hdr-doppelt $HDR 0.mp4 0 "&VideoCodec=hevc" # zwei Werte für einen Parameter
  fall $1-hevc "/Videos/$HDR/hls1/main/0.mp4?MediaSourceId=$HDR&VideoCodec=hevc&AudioCodec=aac&AllowVideoStreamCopy=false&VideoBitrate=8000000&AudioBitrate=128000&TranscodingMaxAudioChannels=2&MaxWidth=1920&SegmentContainer=mp4&hevc-level=150&hevc-profile=main&hevc-rangetype=SDR&runtimeTicks=0&actualSegmentLengthTicks=30000000"
  hls $1-alt $ALT 0.ts 0 ""
  hls $1-alt-extern $ALT 0.ts 0 "&SubtitleStreamIndex=0&SubtitleMethod=Encode"
  hls $1-dreh $DREH 0.ts 0 "$NC"
}
ALLE='["h264","hevc","mpeg2video","vc1","vp8","vp9","av1"]'
conf; satz sw
conf EnableTonemapping=true TonemappingAlgorithm='"hable"' TonemappingRange='"tv"' DownMixStereoAlgorithm='"Dave750"' H264Crf=20 EncoderPreset='"fast"'
hls swtm-hdr $HDR 0.ts 0 "&MaxWidth=1280"
hls swtm-hdr-text $HDR 0.ts 0 "&SubtitleStreamIndex=2&SubtitleMethod=Encode&MaxWidth=1280"
hls swtm-hdr-bild $HDR 1.mp4 30000000 "&SubtitleStreamIndex=3&SubtitleMethod=Encode&MaxWidth=1280"
hls swtm-hlg $HLG 0.ts 0 ""
conf EnableTonemapping=true TonemappingMode='"rgb"' TonemappingPeak=0 TonemappingDesat=1 TonemappingParam=0.5 DeinterlaceMethod='"bwdif"' DeinterlaceDoubleRate=true EncodingThreadCount=3 DownMixStereoAlgorithm='"NightmodeDialogue"' DownMixAudioBoost=1 H265Crf=22 EnableSubtitleExtraction=false EnableAudioVbr=true
hls swalt-hlg $HLG 0.mp4 0 ""; hls swalt-alt $ALT 0.ts 0 ""; hls swalt-sdr-text $SDR 0.ts 0 "$NC&SubtitleStreamIndex=2&SubtitleMethod=Encode"
conf HardwareAccelerationType='"qsv"' EnableTonemapping=true HardwareDecodingCodecs='["vc1","hevc"]'; satz nas; hls nas-hlg $HLG 0.ts 0 ""
conf HardwareAccelerationType='"qsv"' EnableTonemapping=true EnableVppTonemapping=true HardwareDecodingCodecs="$ALLE" EnableIntelLowPowerH264HwEncoder=true AllowHevcEncoding=true EncoderPreset='"slow"'; satz qsv
conf HardwareAccelerationType='"qsv"' EnableTonemapping=true PreferSystemNativeHwDecoder=false HardwareDecodingCodecs="$ALLE"; satz qsvdec
conf HardwareAccelerationType='"qsv"' EnableTonemapping=true EnableHardwareEncoding=false HardwareDecodingCodecs="$ALLE" DeinterlaceMethod='"bwdif"' DeinterlaceDoubleRate=true QsvDevice='"0x56a0"'; satz qsvsw
vaapi() { conf HardwareAccelerationType='"vaapi"' EnableTonemapping=true HardwareDecodingCodecs="$ALLE" AllowHevcEncoding=true "$@"; }
vaapi; satz vaapi
for t in echt "Intel iHD" "Intel i965"; do
  vaapi; server "$t"; n=vaapi-${t#Intel }; satz $n
  vaapi EnableVppTonemapping=true EnableIntelLowPowerH264HwEncoder=true EnableIntelLowPowerHevcHwEncoder=true DeinterlaceDoubleRate=true; hls $n-vpp-hdr $HDR 0.ts 0 ""; hls $n-vpp-hdr-bild $HDR 0.ts 0 "&SubtitleStreamIndex=3&SubtitleMethod=Encode&MaxWidth=1920"; hls $n-vpp-alt $ALT 0.ts 0 ""
  vaapi EnableHardwareEncoding=false; hls $n-sw-sdr-bild $SDR 0.ts 0 "$NC&SubtitleStreamIndex=4&SubtitleMethod=Encode"; hls $n-sw-hdr $HDR 0.ts 0 "&MaxWidth=1280"
  if [ "$t" = "Intel iHD" ]; then conf HardwareAccelerationType='"qsv"' EnableTonemapping=true HardwareDecodingCodecs="$ALLE"; satz qsv-iHD; fi
done
conf HardwareAccelerationType='"nvenc"' EnableTonemapping=true HardwareDecodingCodecs="$ALLE" AllowHevcEncoding=true; satz nvenc
conf HardwareAccelerationType='"v4l2m2m"' HardwareDecodingCodecs="$ALLE"; hls v4l2-sdr $SDR 0.ts 0 "$NC&MaxWidth=1280"
conf AllowHevcEncoding=true AllowAv1Encoding=true DownMixStereoAlgorithm='"Dave750"' EnableAudioVbr=true
W="VideoCodec=h264&AudioCodec=aac&VideoBitrate=5000000&AudioBitrate=192000"
hls remux-ts $SDR 0.ts 0 "&TranscodingMaxAudioChannels=6"
fall remux-mp4 "/Videos/$SDR/hls1/main/-1.mp4?MediaSourceId=$SDR&VideoCodec=h264&AudioCodec=aac&VideoBitrate=90000000&AudioBitrate=640000&SegmentContainer=mp4&runtimeTicks=0&actualSegmentLengthTicks=0"
fall direkt-spulen "/Videos/$SDR/hls1/main/2.mp4?MediaSourceId=$SDR&VideoCodec=h264&AudioCodec=mp3&VideoBitrate=90000000&AudioBitrate=192000&SegmentContainer=mp4&runtimeTicks=60000000&actualSegmentLengthTicks=30000000"
fall ton-kopie "/Videos/$SDR/hls1/main/1.mp4?MediaSourceId=$SDR&VideoCodec=h264&AudioCodec=aac&AllowVideoStreamCopy=false&VideoBitrate=3000000&AudioBitrate=640000&SegmentContainer=mp4&runtimeTicks=30000000&actualSegmentLengthTicks=30000000"
fall hdr-kopie "/Videos/$HDR/hls1/main/0.mp4?MediaSourceId=$HDR&VideoCodec=hevc&AudioCodec=ac3,aac&VideoBitrate=90000000&AudioBitrate=640000&SegmentContainer=mp4&hevc-rangetype=SDR,HDR10&hevc-level=183&runtimeTicks=0&actualSegmentLengthTicks=30000000"
fall av1 "/Videos/$SDR/hls1/main/0.mp4?MediaSourceId=$SDR&VideoCodec=av1&AudioCodec=opus&VideoBitrate=3000000&AudioBitrate=128000&MaxWidth=640&SegmentContainer=mp4&av1-level=19&av1-profile=main&runtimeTicks=0&actualSegmentLengthTicks=30000000"
fall hevc-vbr "/Videos/$HDR/hls1/main/0.mp4?MediaSourceId=$HDR&VideoCodec=hevc&AudioCodec=aac&AllowVideoStreamCopy=false&VideoBitrate=3000000&AudioBitrate=128000&MaxAudioChannels=2&MaxWidth=1280&SegmentContainer=mp4&hevc-level=120&hevc-profile=main&runtimeTicks=0&actualSegmentLengthTicks=30000000"
fall live "/Videos/$SDR/live.m3u8?MediaSourceId=$SDR&$W&AllowVideoStreamCopy=false&SegmentContainer=ts&MinSegments=1"
fall prog-mp4 "/Videos/$SDR/stream.mp4?MediaSourceId=$SDR&$W&AllowVideoStreamCopy=false&MaxWidth=1280&MaxAudioChannels=2"
fall prog-ts "/Videos/$HDR/stream.ts?MediaSourceId=$HDR&$W&StartTimeTicks=30000000&CopyTimestamps=true&SubtitleStreamIndex=2&SubtitleMethod=Encode"
fall prog-mkv-kopie "/Videos/$SDR/stream.mkv?MediaSourceId=$SDR&VideoCodec=h264&AudioCodec=aac&VideoBitrate=90000000&AudioBitrate=640000&SubtitleStreamIndex=2&SubtitleMethod=Embed&SubtitleCodec=srt"
fall prog-webm "/Videos/$SDR/stream.webm?MediaSourceId=$SDR&VideoCodec=vp9&AudioCodec=opus&VideoBitrate=1000000&AudioBitrate=96000&MaxWidth=320&Framerate=12"
for c in mp3 aac flac opus wav; do fall ton-$c "/Audio/$LIED/stream.$c?MediaSourceId=$LIED&AudioCodec=${c/wav/pcm_s16le}&AudioBitrate=192000&MaxAudioChannels=2"; done
fall ton-spulen "/Audio/$LIED/stream.mp4?MediaSourceId=$LIED&AudioCodec=aac&AudioBitrate=640000&StartTimeTicks=50000000&AudioSampleRate=44100"
fall ton-hls "/Audio/$LIED/hls1/main/0.ts?MediaSourceId=$LIED&AudioCodec=aac&AudioBitrate=192000&SegmentContainer=ts&MaxAudioChannels=2&runtimeTicks=0&actualSegmentLengthTicks=30000000"
fall ton-hls-mp4 "/Audio/$LIED/hls1/main/0.mp4?MediaSourceId=$LIED&AudioCodec=flac&SegmentContainer=mp4&runtimeTicks=0&actualSegmentLengthTicks=30000000"
fall ton-universal "/Audio/$LIED/universal?MediaSourceId=$LIED&Container=mp3,aac&TranscodingContainer=mp4&TranscodingProtocol=http&AudioCodec=aac&MaxStreamingBitrate=140000000"
fall ton-universal-hls "/Audio/$LIED/universal?MediaSourceId=$LIED&Container=opus,webm|opus,ts|mp3,mp3,aac,m4a|aac,m4b|aac,webma,webm|webma,wav,ogg&TranscodingContainer=mp4&TranscodingProtocol=hls&AudioCodec=aac&MaxStreamingBitrate=140000000"
# Playlisten
P="MediaSourceId"; Q="$W&SegmentContainer=mp4&MaxFramerate=60&TranscodingMaxAudioChannels=2"
fall m-sdr "/Videos/$SDR/master.m3u8?$P=$SDR&$Q&AllowVideoStreamCopy=false"
fall m-sdr-kopie "/Videos/$SDR/master.m3u8?$P=$SDR&$Q&VideoBitrate=90000000&SubtitleMethod=Hls&SubtitleStreamIndex=2&EnableSubtitlesInManifest=true"
fall m-hdr-kopie "/Videos/$HDR/master.m3u8?$P=$HDR&VideoCodec=hevc&AudioCodec=ac3&VideoBitrate=90000000&AudioBitrate=640000&SegmentContainer=mp4&hevc-rangetype=HDR10&hevc-level=183"
fall m-hdr-tm "/Videos/$HDR/master.m3u8?$P=$HDR&$Q&MaxWidth=1920&h264-level=41&h264-profile=high"
fall m-hlg "/Videos/$HLG/master.m3u8?$P=$HLG&VideoCodec=hevc&AudioCodec=eac3&VideoBitrate=90000000&AudioBitrate=640000&SegmentContainer=mp4&hevc-rangetype=SDR,HDR10,HLG&hevc-level=183&EnableAdaptiveBitrateStreaming=true"
fall m-dreh "/Videos/$DREH/master.m3u8?$P=$DREH&$W&SegmentContainer=ts&VideoBitrate=90000000"
fall m-ton "/Audio/$LIED/master.m3u8?$P=$LIED&AudioCodec=aac&AudioBitrate=192000&SegmentContainer=mp4"
fall l-sdr "/Videos/$SDR/main.m3u8?$P=$SDR&$Q&AllowVideoStreamCopy=false"
fall l-hdr "/Videos/$HDR/main.m3u8?$P=$HDR&$W&SegmentContainer=ts"
fall l-kopie "/Videos/$SDR/main.m3u8?$P=$SDR&VideoCodec=h264&AudioCodec=aac&VideoBitrate=90000000&AudioBitrate=640000&SegmentContainer=mp4"
fall l-ton "/Audio/$LIED/main.m3u8?$P=$LIED&AudioCodec=aac&AudioBitrate=192000&SegmentContainer=ts"
fall l-lang "/Audio/$LIED/main.m3u8?$P=$LIED&Container=opus,webm|opus,ts|mp3,mp3,aac,m4a|aac,m4b|aac&AudioCodec=aac&AudioBitrate=192000&SegmentContainer=ts"
fall u-sdr "/Videos/$SDR/$SDR/Subtitles/2/subtitles.m3u8?SegmentLength=5"
for x in $SDR $HDR $HLG $ALT $DREH $LIED; do get "/Items/$x/PlaybackInfo" > $O/quelle-$x.json; done
grep -c . server.log; tail -5 server.log
echo "Fälle: $nr"
tar -C $O -czf - . >&3
