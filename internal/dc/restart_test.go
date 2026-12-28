// Copyright 2026 horusdb
// SPDX-License-Identifier: Apache-2.0

package dc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/horusdb/horus-operator/internal/mgmt"
)

// viewClient answers with what each node sees, and one keyspace's replicas.
type viewClient struct {
	mgmt.Client
	views    map[string][]mgmt.NodeInfo // by management address
	replicas [][]string
}

func (c viewClient) Nodes(_ context.Context, addr string) ([]mgmt.NodeInfo, error) {
	if v, ok := c.views[addr]; ok {
		return v, nil
	}
	return nil, errors.New("refused")
}

func (c viewClient) Keyspaces(context.Context, string) ([]string, error) { return []string{"ks"}, nil }

func (c viewClient) Ring(context.Context, string, string) (out []mgmt.Range, err error) {
	for _, r := range c.replicas {
		out = append(out, mgmt.Range{Replicas: r})
	}
	return out, nil
}

func TestWhyKeepUp(t *testing.T) {
	// a, b, c and d are this data center's nodes, x, y and z another's. a is
	// to stop.
	for _, tc := range []struct {
		name     string
		replicas [][]string
		cms      []string
		down     map[string][]string // by the node that sees them so
		want     string              // in the reason; "": it may stop
	}{
		{name: "all up", replicas: [][]string{{"a", "b", "c"}}},
		{name: "a replica down", replicas: [][]string{{"a", "b", "c"}}, down: map[string][]string{"c": {"b"}}, want: "keyspace ks needs it, down: b (says pod-c)"},
		{name: "a node down that has none of its ranges", replicas: [][]string{{"a", "b", "c"}, {"b", "c", "d"}}, down: map[string][]string{"b": {"d"}}},
		{name: "both others down", replicas: [][]string{{"a", "b", "c"}}, down: map[string][]string{"a": {"b", "c"}}, want: "down: b (says pod-a), c"},
		{name: "one replica", replicas: [][]string{{"a"}}, down: map[string][]string{"a": {"b"}}},
		{name: "two replicas", replicas: [][]string{{"a", "b"}}},
		{name: "the other of two down", replicas: [][]string{{"a", "b"}}, down: map[string][]string{"c": {"b"}}, want: "down: b"},
		{name: "one down of five", replicas: [][]string{{"a", "b", "c", "d", "e"}}, down: map[string][]string{"b": {"c"}}},
		{name: "one down elsewhere", replicas: [][]string{{"a", "b", "c", "x", "y", "z"}}, down: map[string][]string{"b": {"x"}}},
		{name: "two down elsewhere", replicas: [][]string{{"a", "b", "c", "x", "y", "z"}}, down: map[string][]string{"b": {"x", "y"}}, want: "down: x"},
		{name: "another data center away", replicas: [][]string{{"a", "b", "c", "x", "y", "z"}}, down: map[string][]string{"b": {"x", "y", "z"}}},
		{name: "away, and one down here", replicas: [][]string{{"a", "b", "c", "x", "y", "z"}}, down: map[string][]string{"b": {"c", "x", "y", "z"}}, want: "down: c"},
		{name: "metadata service", cms: []string{"a", "c", "d"}, down: map[string][]string{"b": {"d"}}, want: "metadata service"},
		{name: "metadata service elsewhere", cms: []string{"b", "c", "d"}, down: map[string][]string{"b": {"d"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := viewClient{views: map[string][]mgmt.NodeInfo{}, replicas: tc.replicas}
			var nodes []*node
			for _, me := range []string{"a", "b", "c", "d"} {
				nodes = append(nodes, &node{pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod-" + me}},
					info: &mgmt.NodeInfo{Address: me}, ready: true, addr: "m-" + me})
				for _, o := range []string{"a", "b", "c", "d", "e", "x", "y", "z"} {
					i := mgmt.NodeInfo{Address: o, DataCenter: "dc1", Up: true}
					if o >= "x" {
						i.DataCenter = "dc2"
					}
					for _, d := range tc.down[me] {
						i.Up = i.Up && d != o
					}
					for _, m := range tc.cms {
						i.CMS = i.CMS || m == o
					}
					c.views["m-"+me] = append(c.views["m-"+me], i)
				}
			}
			why, err := whyKeepUp(context.Background(), c, nodes, nodes[0])
			require.NoError(t, err)
			if tc.want == "" {
				require.Empty(t, why)
			} else {
				require.Contains(t, why, tc.want)
			}
			// A node that does not say holds it up.
			delete(c.views, "m-d")
			why, err = whyKeepUp(context.Background(), c, nodes, nodes[0])
			require.NoError(t, err)
			require.NotEmpty(t, why)
		})
	}
}
