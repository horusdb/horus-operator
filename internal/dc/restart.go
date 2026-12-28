// Copyright 2026 horusdb
// SPDX-License-Identifier: Apache-2.0

package dc

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/horusdb/horus-operator/api/v1alpha1"
	"github.com/horusdb/horus-operator/internal/mgmt"
)

// Rolling restarts. The StatefulSets' update strategy is OnDelete: a pod gets
// its rack's new template when this controller deletes it. With RollingUpdate
// the StatefulSet's controller goes on to the next pod once the last one is
// ready, which says that it is in the ring, not that the other nodes see it
// up again: for them, two replicas would then be down at once. So a node that
// is up is restarted only if the others say that its replicas are up.

// restartNext deletes a pod of a rack that lacks the rack's new template, if
// one may go now, and returns what it waits for, if anything.
func (r *Reconciler) restartNext(ctx context.Context, dc *v1.HorusDatacenter, s *appsv1.StatefulSet, rack string,
	nodes []*node, cl mgmt.Client) (waiting string, err error) {
	if s.Status.ObservedGeneration < s.Generation || s.Status.UpdateRevision == "" {
		return "", nil // the new template has no revision yet
	}
	var outdated []*node
	busy := ""
	for _, n := range nodes {
		switch {
		case !n.pod.DeletionTimestamp.IsZero():
			return n.pod.Name + " is stopping", nil
		case n.rack != rack:
		case n.pod.Labels[appsv1.ControllerRevisionHashLabelKey] != s.Status.UpdateRevision:
			outdated = append(outdated, n)
		case !n.ready:
			busy = n.pod.Name + " is starting"
		}
	}
	if len(outdated) == 0 {
		return busy, nil
	}
	sort.Slice(outdated, func(i, j int) bool { return outdated[i].ordinal > outdated[j].ordinal })
	// One that is down first, and whatever the others do: the new template
	// may be what brings it back.
	for _, n := range outdated {
		if !podReady(n.pod) && n.info == nil {
			return "", r.restartPod(ctx, dc, n.pod)
		}
	}
	if busy != "" {
		return busy, nil
	}
	n := outdated[0]
	if n.info == nil {
		return n.pod.Name + " does not answer", nil
	}
	why, err := whyKeepUp(ctx, cl, nodes, n)
	if err != nil {
		return "", err
	}
	if why != "" {
		return fmt.Sprintf("%s is restarted later: %s", n.pod.Name, why), nil
	}
	return "", r.restartPod(ctx, dc, n.pod)
}

func (r *Reconciler) restartPod(ctx context.Context, dc *v1.HorusDatacenter, pod *corev1.Pod) error {
	err := r.Delete(ctx, pod, client.Preconditions{UID: &pod.UID})
	if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
		return nil // gone, or another one already
	}
	if err == nil {
		r.Recorder.Eventf(dc, corev1.EventTypeNormal, "RestartingNode", "restarting %s with its new template", pod.Name)
	}
	return err
}

// whyKeepUp returns why a node that is up may not stop now; "" if it may. The
// other nodes of a range must be enough without it, as every ready node of
// the data center sees them:
//
//   - in its data center, a majority of the range's replicas there
//     (LOCAL_QUORUM);
//   - in all, a majority (QUORUM, and Accord's transactions), unless there is
//     none with it either: another data center that is away does not hold up
//     this one.
//
// What too few replicas make impossible is not asked for: with one or two of
// them, a restart always takes the majority away; of two, the other must be
// up. The metadata service's members must be a majority likewise.
func whyKeepUp(ctx context.Context, cl mgmt.Client, nodes []*node, stop *node) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	down := map[string]string{} // address -> who says so
	dcOf := map[string]string{}
	var cms []string
	asked := ""
	for _, n := range nodes {
		if !n.ready {
			continue
		}
		seen, err := cl.Nodes(ctx, n.addr)
		if err != nil {
			return fmt.Sprintf("%s does not say which nodes it sees up: %v", n.pod.Name, err), nil
		}
		for _, o := range seen {
			dcOf[o.Address] = o.DataCenter
			if !o.Up {
				down[o.Address] = n.pod.Name
			}
			if o.CMS && !slices.Contains(cms, o.Address) {
				cms = append(cms, o.Address)
			}
		}
		asked = n.addr
	}
	if asked == "" {
		return "no node is ready", nil
	}
	self := stop.info.Address
	// check returns the nodes that are down, if members lack enough of them
	// without self.
	check := func(members []string, unlessLost bool) string {
		if !slices.Contains(members, self) || len(members) < 2 {
			return ""
		}
		var missing []string
		for _, m := range members {
			if by, ok := down[m]; ok && m != self {
				missing = append(missing, fmt.Sprintf("%s (says %s)", m, by))
			}
		}
		up := len(members) - 1 - len(missing)
		need := len(members)/2 + 1
		if len(members) == 2 {
			need = 1
		}
		if up >= need || unlessLost && up+1 < need {
			return ""
		}
		sort.Strings(missing)
		return "down: " + strings.Join(missing, ", ")
	}
	if why := check(cms, true); why != "" {
		return "the metadata service needs it, " + why, nil
	}
	keyspaces, err := cl.Keyspaces(ctx, asked)
	if err != nil {
		return "", err
	}
	for _, ks := range keyspaces {
		ring, err := cl.Ring(ctx, asked, ks)
		if err != nil {
			return "", err
		}
		for _, rg := range ring {
			local := slices.DeleteFunc(slices.Clone(rg.Replicas), func(a string) bool { return dcOf[a] != dcOf[self] })
			why := check(local, false)
			if why == "" {
				why = check(rg.Replicas, true)
			}
			if why != "" {
				return fmt.Sprintf("keyspace %s needs it, %s", ks, why), nil
			}
		}
	}
	return "", nil
}
