// Copyright 2026 horusdb
// SPDX-License-Identifier: Apache-2.0

package dc_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1 "github.com/horusdb/horus-operator/api/v1alpha1"
	"github.com/horusdb/horus-operator/internal/testenv"
)

// TestRollingRestart checks that pods are restarted one at a time, none
// while the nodes see another replica as down, though its pod is ready, and
// that one that is down is restarted whatever the others do.
func TestRollingRestart(t *testing.T) {
	env, s := testenv.StartEnv(t)
	f := testenv.NewFakeCluster()
	c := testenv.StartManager(t, env, s, f)
	ns := "rolling"
	testenv.Namespace(t, c, ns)
	require.NoError(t, c.Create(context.Background(), &v1.HorusDatacenter{ObjectMeta: metav1.ObjectMeta{Name: "dc1", Namespace: ns},
		Spec: v1.HorusDatacenterSpec{ClusterName: "c1", Image: "horus:test", Size: 3}}))
	pods := []string{"c1-dc1-rack1-0", "c1-dc1-rack1-1", "c1-dc1-rack1-2"}
	uids := func() (out []types.UID) {
		for _, p := range pods {
			pod := &corev1.Pod{}
			if c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: p}, pod) != nil {
				out = append(out, "")
				continue
			}
			out = append(out, pod.UID)
		}
		return out
	}
	dcNow := func() *v1.HorusDatacenter { return get(t, c, ns, "dc1", &v1.HorusDatacenter{}) }
	ready := func(restart string) func() bool {
		return func() bool {
			d := dcNow()
			return d.Status.Phase == v1.PhaseReady && d.Status.ReadyNodes == 3 && d.Status.LastRollingRestart == restart
		}
	}
	require.Eventually(t, ready(""), 30*time.Second, 50*time.Millisecond)
	require.Equal(t, appsv1.OnDeleteStatefulSetStrategyType, get(t, c, ns, "c1-dc1-rack1", &appsv1.StatefulSet{}).Spec.UpdateStrategy.Type)

	// Seen as down by the others: nothing is restarted, and the status says
	// why.
	before := uids()
	f.Unseen(pods[0], true)
	update(t, c, ns, "dc1", func(d *v1.HorusDatacenter) { d.Spec.RollingRestartRequestedAt = "1" })
	require.Eventually(t, func() bool {
		m := condition(dcNow(), v1.ConditionReady)
		return m != nil && strings.Contains(m.Message, pods[2]+" is restarted later")
	}, 20*time.Second, 50*time.Millisecond)
	time.Sleep(time.Second)
	require.Equal(t, before, uids())
	f.Unseen(pods[0], false)
	require.Eventually(t, ready("1"), 60*time.Second, 50*time.Millisecond)
	after := uids()
	for i := range pods {
		require.NotEqual(t, before[i], after[i])
	}

	// One that is down first, though the others then miss a replica.
	f.Kill(pods[0])
	require.Eventually(t, func() bool { return dcNow().Status.ReadyNodes == 2 }, 40*time.Second, 50*time.Millisecond)
	update(t, c, ns, "dc1", func(d *v1.HorusDatacenter) { d.Spec.RollingRestartRequestedAt = "2" })
	require.Eventually(t, func() bool { now := uids(); return now[0] != after[0] }, 20*time.Second, 20*time.Millisecond)
	require.Equal(t, after[1:], uids()[1:])
	require.Eventually(t, ready("2"), 60*time.Second, 50*time.Millisecond)
}
