package imagecache

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"company-self-hosted-runners/blocks/go-library/jsonfile"

	"github.com/distribution/reference"
)

const (
	CurrentOfferLink = "current"
	offerFile        = "offer.json"
)

type Offer struct {
	ID     string
	Parts  map[string]string
	Images []OfferedImage
}

type OfferedImage struct {
	Name       string
	Digest     string
	PulledAt   time.Time
	Dockers    []string
	Layout     string
	ParsedName reference.Named `json:"-"`
}

func (i OfferedImage) Reference() Reference {
	return Reference{Name: i.Name, Digest: i.Digest}
}

func (i OfferedImage) IsFor(docker string) bool {
	return slices.Contains(i.Dockers, docker)
}

func (o Offer) ImagesFor(docker string) []OfferedImage {
	var images []OfferedImage
	for _, image := range o.Images {
		if image.IsFor(docker) {
			images = append(images, image)
		}
	}
	return images
}

func OfferPartAppliedFile(docker string) string {
	return "offer-part-applied-to-" + docker + "-docker"
}

func OfferFile(offerFolder string) string {
	return filepath.Join(offerFolder, offerFile)
}

func LayoutOfOfferedImage(offerFolder string, image OfferedImage) string {
	return filepath.Join(offerFolder, ImageLayoutsFolder, image.Layout)
}

func OfferOf(id string, parts map[string]string, laidOut []LaidOutImage) Offer {
	offer := Offer{ID: id, Parts: parts, Images: []OfferedImage{}}
	for _, image := range laidOut {
		offer.Images = append(offer.Images, OfferedImage{
			Name: image.Image.Name, Digest: image.Image.Digest, PulledAt: image.Image.PulledAt,
			Dockers: DockersInOrder(image.Image.Dockers), Layout: image.Layout, ParsedName: image.Image.ParsedName,
		})
	}
	return offer
}

func WriteOffer(offerFolder string, offer Offer) error {
	return jsonfile.Write(OfferFile(offerFolder), offer)
}

func ReadOffer(offerFolder string) (Offer, error) {
	data, err := os.ReadFile(OfferFile(offerFolder))
	if err != nil {
		return Offer{}, err
	}
	var offer Offer
	if err := json.Unmarshal(data, &offer); err != nil {
		return Offer{}, err
	}
	if offer.ID == "" {
		return Offer{}, errors.New("the offer has no id")
	}
	if len(offer.Parts) != len(Dockers) || slices.ContainsFunc(Dockers, func(docker string) bool {
		return offer.Parts[docker] == ""
	}) {
		return Offer{}, errors.New("the offer does not name a part for each Docker")
	}
	for index, image := range offer.Images {
		named, err := image.wellFormedName()
		if err != nil {
			return Offer{}, fmt.Errorf("an image of the offer is not well-formed, because %w: %q", err, image.Name)
		}
		offer.Images[index].ParsedName = named
	}
	return offer, nil
}

func (i OfferedImage) wellFormedName() (reference.Named, error) {
	switch {
	case !AreDockers(i.Dockers) || !slices.Equal(i.Dockers, DockersInOrder(i.Dockers)):
		return nil, errors.New("its Dockers are not one or more of the known Dockers, each once and in order")
	case !filepath.IsLocal(i.Layout) || filepath.Base(i.Layout) != i.Layout:
		return nil, errors.New("its layout is not a folder of the offer")
	}
	return i.Reference().WellFormedName()
}

func AreDockers(dockers []string) bool {
	known := DockersInOrder(dockers)
	return len(known) > 0 && len(known) == len(dockers)
}

func DockersInOrder(dockers []string) []string {
	var ordered []string
	for _, docker := range Dockers {
		if slices.Contains(dockers, docker) {
			ordered = append(ordered, docker)
		}
	}
	return ordered
}
