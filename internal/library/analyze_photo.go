package library

import (
	"os"
	"time"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
	"git.3dns.eu/3DNS/instant-server/internal/images"
	"git.3dns.eu/3DNS/instant-server/internal/store"
)

var orientations = []dto.ImageOrientation{"", dto.ImageOrientationTopLeft, dto.ImageOrientationTopRight, dto.ImageOrientationBottomRight, dto.ImageOrientationBottomLeft,
	dto.ImageOrientationLeftTop, dto.ImageOrientationRightTop, dto.ImageOrientationRightBottom, dto.ImageOrientationLeftBottom}

// photo trägt das Foto als sein eigenes Bild ein und liest, was die Kamera dazu geschrieben hat (PhotoProvider). Ein unlesbares Foto bleibt
// ein Eintrag mit Bild; Titel, Bewertung und Schlagwörter aus XMP werden nicht gelesen.
func (x *analyzer) photo(i *store.Item) error {
	st, err := os.Stat(i.Path)
	if err != nil {
		return err
	}
	if m := dto.At(st.ModTime()); i.Image(dto.ImageTypePrimary, 0) == nil || i.Image(dto.ImageTypePrimary, 0).Path != i.Path || differs(m.Time, i.Image(dto.ImageTypePrimary, 0).DateModified) {
		i.SetImage(store.Image{Type: dto.ImageTypePrimary, Path: i.Path, DateModified: m})
	}
	p, err := images.ReadPhoto(i.Path)
	if err != nil {
		x.s.Log.Warn("Foto lässt sich nicht auslesen", "datei", i.Path, "fehler", err)
		return nil
	}
	d := &i.Data
	i.Width, i.Height, i.Overview = p.Size.Width, p.Size.Height, p.Comment
	d.CameraMake, d.CameraModel, d.Software, d.Orientation = p.Make, p.Model, p.Software, string(orientations[p.Orientation])
	d.ExposureTime, d.FocalLength, d.Aperture, d.ShutterSpeed = p.ExposureTime, p.FocalLength, p.Aperture, p.Shutter
	d.Latitude, d.Longitude, d.Altitude, d.IsoSpeed = p.Latitude, p.Longitude, p.Altitude, p.ISO
	if t := p.Taken; !t.IsZero() {
		i.PremiereDate, i.ProductionYear = dto.At(t), dto.P(t.Year())
		// Die Kamera nennt keine Zeitzone, gemeint ist die des Servers.
		i.DateCreated = dto.At(time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local).UTC())
	}
	return nil
}
