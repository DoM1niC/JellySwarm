package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

type attachmentJob struct {
	index int
	name  string
}

// attachmentJobs benennt die Anhänge in der Ablage. Namen aus dem Medium werden auf den reinen Dateinamen gekürzt; fehlt er oder ist er
// schon vergeben, gilt die Nummer. mjpeg sind Titelbilder, die ffmpeg nicht als Anhang herausgibt.
func attachmentJobs(list []dto.MediaAttachment) []attachmentJob {
	var jobs []attachmentJob
	used := map[string]bool{}
	for _, a := range list {
		if strings.EqualFold(a.Codec, "mjpeg") {
			continue
		}
		name := SafeLeafName(a.FileName)
		if name == "" || used[name] || strings.HasPrefix(name, ".tmp-") {
			name = strconv.Itoa(a.Index)
		}
		used[name] = true
		jobs = append(jobs, attachmentJob{a.Index, name})
	}
	return jobs
}

// ExtractAttachments löst alle Anhänge (meist Schriften) heraus, die noch nicht abgelegt sind. path ist „“ für das Medium selbst oder
// eine externe .mks-Datei mit eigenen Anhängen; der Ordner ist in beiden Fällen AttachmentFolder(source.Id).
func (s *Service) ExtractAttachments(ctx context.Context, source *dto.MediaSourceInfo, path string) error {
	folder, ok := s.AttachmentFolder(source.Id)
	if !ok {
		return ErrNoCache
	}
	list, input := source.MediaAttachments, ""
	var err error
	if path == "" || path == source.Path {
		input, err = InputPath(source)
	} else {
		mks := &dto.MediaSourceInfo{Path: path, Protocol: PathProtocol(path)}
		var info *Info
		if info, err = s.Probe(ctx, Request{Source: mks}); err == nil {
			list, input = info.Attachments, InputArgument(path, mks)
		}
	}
	if err != nil {
		return err
	}
	return s.extractAttachments(ctx, folder, input, attachmentJobs(list))
}

func (s *Service) extractAttachments(ctx context.Context, folder, input string, jobs []attachmentJob) error {
	missing := func() []attachmentJob {
		return slices.DeleteFunc(slices.Clone(jobs), func(j attachmentJob) bool { return fileSize(filepath.Join(folder, j.name)) > 0 })
	}
	if len(missing()) == 0 {
		return nil
	}
	_, err := s.once(ctx, "attachments:"+folder+"\x00"+input, func(ctx context.Context) (any, error) {
		todo := missing()
		if len(todo) == 0 {
			return nil, nil
		}
		return nil, s.intoCache(folder, func(tmp string) error {
			args := []string{"-nostdin", "-y"}
			for _, j := range todo {
				args = append(args, "-dump_attachment:"+strconv.Itoa(j.index), filepath.Join(tmp, strconv.Itoa(j.index)))
			}
			// Ohne Bild- oder Tonspur endet ffmpeg mit einem Fehler, die Anhänge liegen dann trotzdem da: Es zählen die Dateien.
			err := s.runExtraction(ctx, append(args, "-i", input, "-t", "0", "-f", "null", "-"))
			if err != nil && !isExit(err) {
				return err
			}
			done := 0
			for _, j := range todo {
				file := filepath.Join(tmp, strconv.Itoa(j.index))
				if fileSize(file) == 0 {
					s.log.Warn("Anhang nicht herausgelöst", "nummer", j.index, "name", j.name)
					continue
				}
				if err := os.Rename(file, filepath.Join(folder, j.name)); err != nil {
					return err
				}
				done++
			}
			if done == 0 {
				return errors.Join(errors.New("ffmpeg lieferte keinen Anhang"), err)
			}
			return nil
		})
	})
	return err
}

// Attachment liefert einen einzelnen Anhang samt Pfad zur herausgelösten Datei.
func (s *Service) Attachment(ctx context.Context, source *dto.MediaSourceInfo, index int) (dto.MediaAttachment, string, error) {
	folder, ok := s.AttachmentFolder(source.Id)
	if !ok {
		return dto.MediaAttachment{}, "", ErrNoCache
	}
	jobs := attachmentJobs(source.MediaAttachments)
	j := slices.IndexFunc(jobs, func(j attachmentJob) bool { return j.index == index })
	if j < 0 {
		return dto.MediaAttachment{}, "", fmt.Errorf("%w: Anhang %d", ErrNotFound, index)
	}
	a := source.MediaAttachments[slices.IndexFunc(source.MediaAttachments, func(a dto.MediaAttachment) bool { return a.Index == index })]
	path := filepath.Join(folder, jobs[j].name)
	if fileSize(path) == 0 {
		input, err := InputPath(source)
		if err == nil {
			err = s.extractAttachments(ctx, folder, input, jobs)
		}
		if err != nil {
			return a, "", err
		}
		if fileSize(path) == 0 {
			return a, "", fmt.Errorf("%w: Anhang %d", ErrNotFound, index)
		}
	}
	return a, path, nil
}
