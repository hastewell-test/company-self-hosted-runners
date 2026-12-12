package imagecache

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"company-self-hosted-runners/blocks/go-library/imagelayout"
	"company-self-hosted-runners/blocks/go-library/jsonfile"
)

const (
	CurrentOfferLink = "current"
	offerFile        = "offer.json"
)

type Offer struct {
	ID     string
	Images []OfferedImage
}

type OfferedImage struct {
	Name     string
	Digest   string
	PulledAt time.Time
	Layout   string
}

func (i OfferedImage) Reference() Reference {
	return Reference{Name: i.Name, Digest: i.Digest}
}

func OfferFile(offerFolder string) string {
	return filepath.Join(offerFolder, offerFile)
}

func LayoutOfOfferedImage(offerFolder string, image OfferedImage) string {
	return filepath.Join(offerFolder, imageLayoutsFolder, image.Layout)
}

func OfferOf(id string, laidOut []LaidOutImage) Offer {
	offer := Offer{ID: id, Images: []OfferedImage{}}
	for _, image := range laidOut {
		offer.Images = append(offer.Images, OfferedImage{
			Name: image.Image.Name, Digest: image.Image.Digest, PulledAt: image.Image.PulledAt, Layout: image.Layout,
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
	for _, image := range offer.Images {
		if problem := image.problem(); problem != "" {
			return Offer{}, fmt.Errorf("an image of the offer is not well-formed, because %s: %q", problem, image.Name)
		}
	}
	return offer, nil
}

func (i OfferedImage) problem() string {
	name, err := ParseImageName(i.Name)
	switch {
	case err != nil || name.String() != i.Name:
		return "its name is not a full image name"
	case !imagelayout.IsDigest(i.Digest) || !namesDigest(name, i.Digest):
		return "its digest is not one"
	case !filepath.IsLocal(i.Layout) || filepath.Base(i.Layout) != i.Layout:
		return "its layout is not a folder of the offer"
	}
	return ""
}
