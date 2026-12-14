package environments_test

import (
	"context"
	"fmt"
	"time"

	"github.com/r59q/forge-tools/forge-environments/library/environments"
	"github.com/r59q/forge-tools/forge-environments/library/fakeprovider"
)

func ExampleBroker() {
	ctx := context.Background()
	now := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	provider := fakeprovider.New(fakeprovider.Config{
		Name: "fake-cloud",
		Now:  func() time.Time { return now },
	})

	broker, err := environments.New(ctx, environments.Config{
		Store:     &environments.MemoryStore{},
		Providers: map[string]environments.Provider{"fake-cloud": provider},
		Now:       func() time.Time { return now },
	})
	if err != nil {
		panic(err)
	}
	defer broker.Close()

	deadline := now.Add(time.Hour)
	res, err := broker.Create(ctx, environments.CreateInput{
		Vendor:    "fake-cloud",
		Segment:   environments.SegmentOnDemand,
		Spec:      environments.Spec{Name: "preview", Image: "ubuntu-24.04"},
		ExpiresAt: &deadline,
	})
	if err != nil {
		panic(err)
	}

	work, err := broker.RunWorkload(ctx, res.ID, environments.WorkloadInput{
		Command: []string{"echo", "ready"},
	})
	if err != nil {
		panic(err)
	}

	demo, err := broker.RequestDemo(ctx, res.ID, environments.DemoInput{
		Port:     8080,
		Protocol: "https",
		Name:     "preview",
	})
	if err != nil {
		panic(err)
	}

	fmt.Println(res.Segment, res.State, work.ExitCode, string(work.Stdout), demo.URL)

	if err = broker.CloseDemo(ctx, res.ID, demo.ID); err != nil {
		panic(err)
	}
	if err = broker.Delete(ctx, res.ID); err != nil {
		panic(err)
	}
	// Output:
	// on_demand running 0 echo ready https://10.0.0.1:8080/fake-cloud-demo-1
}
