package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"

	"company-self-hosted-runners/blocks/go-library/githubapp"

	"github.com/actions/scaleset"
)

func main() {
	ctx := context.Background()
	app, err := githubapp.FromSettings(slog.Default())
	check(err)
	configURL := "https://github.com/hastewell-test"
	installationID, err := app.InstallationID(ctx, configURL)
	check(err)
	client, err := scaleset.NewClientWithJWTProvider(scaleset.ClientWithJWTProviderConfig{
		GitHubConfigURL: configURL,
		InstallationID:  installationID,
		SystemInfo:      scaleset.SystemInfo{System: "e2e-scale-set-labels", Version: "1"},
	}, scaleset.JWTProviderFunc(app.JWT))
	check(err)
	group, err := client.GetRunnerGroupByName(ctx, "member-hosted")
	check(err)
	for _, name := range os.Args[1:] {
		scaleSet, err := client.GetRunnerScaleSet(ctx, group.ID, name)
		check(err)
		if scaleSet == nil {
			fmt.Println(name, "is not registered")
			continue
		}
		fmt.Println(name, "id", scaleSet.ID, "labels", labelNames(scaleSet.Labels))
		if name != "sasun-argebiz-linux-ephemeral" {
			continue
		}
		wanted := &scaleset.RunnerScaleSet{
			Name: name, RunnerGroupID: group.ID,
			Labels: []scaleset.Label{{Name: "sasun-argebiz"}, {Name: "linux-e2e"}, {Name: "ephemeral"}},
		}
		updated, err := client.UpdateRunnerScaleSet(ctx, scaleSet.ID, wanted)
		check(err)
		fmt.Println(name, "update answered labels", labelNames(updated.Labels))
		again, err := client.GetRunnerScaleSet(ctx, group.ID, name)
		check(err)
		fmt.Println(name, "labels after update", labelNames(again.Labels))
		check(client.DeleteRunnerScaleSet(ctx, scaleSet.ID))
		fmt.Println(name, "removed")
	}
}

func labelNames(labels []scaleset.Label) []string {
	var names []string
	for _, label := range labels {
		names = append(names, label.Type+":"+label.Name)
	}
	return names
}

func check(err error) {
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
}
