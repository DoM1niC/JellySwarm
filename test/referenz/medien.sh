#!/bin/bash
# Erzeugt eine kleine Test-Mediathek mit echten Titeln (Inhalt sind Testbilder). Läuft im Jellyfin-Abbild: medien.sh <zielordner>
set -euo pipefail
Z=$1; F=/usr/lib/jellyfin-ffmpeg/ffmpeg; [ -x $F ] || F=ffmpeg
[ -e "$Z/fertig" ] && exit 0
video() { # ziel dauer größe codec weitere-optionen
  mkdir -p "$(dirname "$1")"; local z=$1 d=$2 g=$3 c=$4; shift 4
  $F -nostdin -v error -y -f lavfi -i "testsrc2=s=$g:r=24:d=$d" -f lavfi -i "sine=440:d=$d" "$@" -c:v "$c" -pix_fmt yuv420p -g 48 -preset ultrafast -c:a aac -ac 2 -shortest "$z"
}
S=/tmp/u.srt; printf '1\n00:00:01,000 --> 00:00:04,000\nHallo Welt\n\n2\n00:00:05,000 --> 00:00:08,000\n<i>Zweite</i> Zeile\n' > $S
M="$Z/Filme"
video "$M/The Matrix (1999)/The Matrix (1999).mp4" 60 1280x720 libx264 &
video "$M/Inception (2010)/Inception (2010) - 1080p.mkv" 40 1920x1080 libx264 &
video "$M/Inception (2010)/Inception (2010) - 720p.mkv" 40 1280x720 libx264 &
wait
video "$M/Interstellar.2014.German.DL.1080p.BluRay.x264-GRP.mkv" 30 1920x800 libx264 &
video "$M/Fight Club (1999) [imdbid-tt0137523]/Fight Club (1999).mkv" 30 1280x720 libx265 &
video "$M/Fight Club (1999) [imdbid-tt0137523]/trailers/Trailer.mp4" 8 640x360 libx264 &
wait
mkdir -p "$M/Heat (1995)"
$F -nostdin -v error -y -f lavfi -i "testsrc2=s=1280x720:r=24:d=60" -f lavfi -i "sine=440:d=60" -f lavfi -i "sine=880:d=60" -i $S -i $S -map 0 -map 1 -map 2 -map 3 -map 4 -c:v libx264 -preset ultrafast -pix_fmt yuv420p -g 48 -c:a:0 ac3 -c:a:1 aac -c:s srt \
  -metadata:s:a:0 language=ger -metadata:s:a:1 language=eng -metadata:s:s:0 language=ger -metadata:s:s:1 language=eng -disposition:s:0 forced -disposition:a:0 default "$M/Heat (1995)/Heat (1995).mkv"
cp $S "$M/Heat (1995)/Heat (1995).fr.srt"
cat > "$M/Heat (1995)/Heat (1995).nfo" <<N
<?xml version="1.0" encoding="utf-8"?>
<movie><title>Heat (aus NFO)</title><plot>Handlung aus der NFO.</plot><year>1995</year><mpaa>FSK-16</mpaa><rating>8.1</rating><genre>Krimi</genre><genre>Drama</genre><studio>Warner</studio><uniqueid type="imdb" default="true">tt0113277</uniqueid><tmdbid>949</tmdbid><actor><name>Al Pacino</name><role>Vincent Hanna</role><type>Actor</type><sortorder>0</sortorder></actor><director>Michael Mann</director><tag>raub</tag><lockdata>false</lockdata></movie>
N
$F -nostdin -v error -y -f lavfi -i "testsrc2=s=400x600:d=1" -frames:v 1 "$M/Heat (1995)/poster.jpg"
$F -nostdin -v error -y -f lavfi -i "testsrc2=s=1280x720:d=1" -frames:v 1 "$M/Heat (1995)/fanart.jpg"
T="$Z/Serien"
for e in 1 2 3; do video "$T/Breaking Bad (2008)/Season 01/Breaking Bad - S01E0$e.mkv" 20 1280x720 libx264 & done; wait
for e in 1 2; do video "$T/Breaking Bad (2008)/Season 02/Breaking Bad S02E0$e.mkv" 20 1280x720 libx264 & done
video "$T/Breaking Bad (2008)/Specials/Breaking Bad S00E01.mkv" 10 640x360 libx264 & wait
video "$T/BoJack.Horseman/S01E01.mp4" 15 1280x720 libx264 &
video "$T/BoJack.Horseman/S01E02-E03.mp4" 15 1280x720 libx264 &
video "$T/Dark/Staffel 1/Dark.S01E01.German.1080p.WEB.x264.mkv" 15 1920x1080 libx264 & wait
A="$Z/Musik/Testkünstler/Erstes Album (2001)"; mkdir -p "$A"
for n in 1 2 3; do $F -nostdin -v error -y -f lavfi -i "sine=$((n*220)):d=20" -metadata title="Lied $n" -metadata artist="Testkünstler" -metadata album_artist="Testkünstler" -metadata album="Erstes Album" -metadata track=$n/3 -metadata date=2001 -metadata genre=Rock -c:a libmp3lame "$A/0$n - Lied $n.mp3"; done
$F -nostdin -v error -y -f lavfi -i "sine=330:d=20" -metadata title="Flac-Lied" -metadata artist="Testkünstler" -metadata album="Erstes Album" -metadata track=4 "$A/04 - Flac-Lied.flac"
$F -nostdin -v error -y -f lavfi -i "testsrc2=s=500x500:d=1" -frames:v 1 "$A/cover.jpg"
P="$Z/Fotos/Urlaub"; mkdir -p "$P"; for n in 1 2; do $F -nostdin -v error -y -f lavfi -i "testsrc2=s=800x600:d=1" -vf "hue=h=$((n*90))" -frames:v 1 "$P/bild$n.jpg"; done
touch "$Z/fertig"; du -sh "$Z"; find "$Z" -type f | wc -l
