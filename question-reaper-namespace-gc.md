# Question: should the reaper sweep the whole namespace, or only its own instance?

`DeleteContainersOlderThan`, `DeleteServicesOlderThan` and `DeleteConfigMapsOlderThan`
(`internal/backend/delete.go`) select resources with:

```go
LabelSelector: config.LabelKubedock + "=true"
```

That is every kubedock resource in the namespace, with no `kubedock.id` in the
selector, and it runs on the reaper tick, which is enabled by default
(`--reapmax` is `60m`).

So when two kubedock instances share a namespace (without `--lock`, or with the
lock held by one of them while the other was started before it), each of them
deletes the pods, services and configmaps of the other one once they are older
than `reapmax`. The instance that lost them does not know: it still answers
`running` for those containers from its in-memory database, and the client sees
a container that has disappeared from the cluster.

The doc comment of the sweep says it is for "lingering containers ... not
stored in the local in memory database", which reads as crash garbage
collection, but the implementation does not look at the local database either -
it deletes anything old, owned or not.

Two ways out, and they are not equivalent, so this is a policy question:

1. Add the instance to the selector (`kubedock=true,kubedock.id=<config.ID>`).
   An instance then only cleans what it created. Crash garbage from a dead
   instance is no longer collected by anyone except `--prune-start` and the
   exit handler of that same instance id, so a namespace that had a kubedock
   crash needs a manual or `--prune-start` pass before it is clean.

2. Keep the namespace-wide sweep, and make it safe by other means: require
   `--lock` (or refuse to start) when a namespace already carries resources of
   another live instance id, and document one-namespace-per-instance.

We lean towards 1 for safety, but 2 keeps the current crash-garbage behaviour,
which is presumably why the sweep is namespace-wide. Which do you want
upstream? A third option, sweeping other ids only for resources that are old
enough to be certainly dead (a second, much larger threshold), seemed too
subtle to propose.
