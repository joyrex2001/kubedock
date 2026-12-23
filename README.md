# Kubedock

Kubedock is a minimal implementation of the docker api that will orchestrate containers on a kubernetes cluster, rather than running containers locally. The main driver for this project is to run tests that require docker-containers inside a container, without the requirement of running docker-in-docker within resource-heavy containers. Containers that are orchestrated by kubedock are considered short-lived and ephemeral and not intended to run production services. An example use case is running [testcontainers-java](https://www.testcontainers.org) enabled unit-tests in a tekton pipeline. In this use case, running kubedock in a sidecar can help orchestrate containers inside the kubernetes cluster instead of within the task container itself.

## Quick start

Running this locally with a testcontainers enabled unit-test requires running kubedock with port-forwarding enabled (`kubedock server --port-forward`). After that, start the unit tests in another terminal with the below environment variables set, for example:

```bash
export TESTCONTAINERS_RYUK_DISABLED=true  ## optional, can be enabled
export TESTCONTAINERS_CHECKS_DISABLE=true ## optional, can be enabled
export DOCKER_HOST=tcp://127.0.0.1:2475
mvn test
```

The default configuration for kubedock is to orchestrate in the namespace that has been set in the current context. This can be overridden with the `-n` argument (or via the `NAMESPACE` environment variable). The service requires permissions to create pods, services and configmaps. If namespace locking is used, the service also requires permissions to create leases in the namespace.

To see a complete list of available options: `kubedock --help`.

# Implementation

When kubedock is started with `kubedock server` it will start an API server on port :2475, which can be used as a drop-in replacement for the default docker api server. Additionally, kubedock can also start listening on a unix socket (`docker.sock`).

## Containers

Container API calls are translated towards kubernetes pods. When a container is started, it will create a kubernetes service within the cluster and map the ports to that of the container (note that only tcp is supported). This will make it accessible for use within the cluster (e.g. within a containerized pipeline within that same cluster). It is also possible to create port-forwards for the ports that should be exposed with the `--port-forward` argument. These are however not very performant, nor stable and are intended for local debugging. If the ports should be exposed on localhost as well, but port-forwarding is not required, they can be made available via the built-in reverse-proxy. This can be enabled with the `--reverse-proxy` argument and is mutually exclusive with `--port-forward`.

Starting a container is a blocking call that will wait until it results in a running pod. By default it will wait for a maximum of 1 minute, but this is configurable with the `--timeout` argument. The logs API calls will always return the complete history of logs, and doesn't differentiate between stdout/stderr. All log output is sent as stdout. Executions in the containers are supported. An execution with a working directory (`docker exec -w`) runs its command through `sh`, as kubernetes cannot set the working directory of an execution, so it needs `sh` in the image. Kubernetes runs an execution as the user of the container, so an execution with a user (`docker exec -u`) is only accepted as that user, and environment variables for an execution (`docker exec -e`) are not supported.

Unlike docker, which refuses to attach to a container that has not started, an attach starts the container it attaches to, and streams what the container produces from its start. An attach that arrives after the container exited reads that same history from the logs, because kubernetes does not attach to a container that has terminated.

The output of a container that an attach starts is read from its logs until the attach to it is connected, and is carried by the attach after that. Two things follow from the two. The logs of a container are a single stream that cannot tell stdout from stderr, so whatever is read from them arrives as stdout; the attach does keep the two apart. And what a container writes between the logs and the attach is a window of one request: a container that ends inside that window, as one that fails the instant it starts on a node that still has to pull its image, is read entirely from its logs and reaches a client that keeps the two streams apart as stdout. A container that lives past the window, which includes one that fails after a second of startup, reaches the client with stdout and stderr apart.

By default, all containers will be orchestrated using kubernetes pods. If a container has been given a specific name, this will be visible in the name of the pod. If the label `com.joyrex2001.kubedock.name-prefix` has been set, this will be added as a prefix to the name. This can also be set with the environment variable `POD_NAME_PREFIX` or with the `--pod-name-prefix` argument.

The containers that kubedock creates will be started with the `default` service account. This can be changed with the `--service-account` argument. Note that this is not the service account of kubedock itself. When deploying kubedock, make sure that the deployment/pod configuration of kubedock itself is using a service account with the proper permissions. If required, the uid of the user that runs inside the container can also be enforced with the `--runas-user` argument and the `com.joyrex2001.kubedock.runas-user` label.

## Volumes

Volumes are implemented by copying the source content to the container by means of an init-container that is started before the actual container is started. By default the kubedock image with the same version as the running kubedock is used as the init container. However, this can be any image that has tar available and can be configured with the `--initimage` argument.

Volumes are one-way copies and ephemeral. This typically means, any data that is written into the volume is not available locally. This also means that mounts to devices, or sockets are not supported (e.g. mounting a docker-socket). Volumes that point to a single file will be converted to a configmap (and are always implicitly read-only).

Named volumes can be created, listed, inspected and removed via the volume api (e.g. by docker compose). By default they are not backed by storage: mounts of type volume, and binds that name a volume rather than a local path (`-v cache:/data`), are ignored; the container writes to its own ephemeral filesystem, and the data is not shared between containers or kept when the container is recreated.

With `--named-volumes=pvc` every named volume is backed by a persistent volume claim (`kdvol-<name>` in the kubedock namespace, `ReadWriteOnce`, requesting `--named-volume-size`, 1Gi by default). The claim is created when a volume is created through the volume api or when a container mounts it, is reused by every container that mounts it, and is deleted with the volume (`docker volume rm` / `docker volume prune`). Claims are not labeled as kubedock resources, so they outlive the containers and the kubedock instance and are only removed through the volume api. This needs create/get/list/delete rights on `persistentvolumeclaims`, and `ReadWriteOnce` means containers using the same volume on different nodes need a storage class that supports it.

A copy into a container streams from the client to the container. A copy out of a container goes through a temporary file in `$TMPDIR` (`/tmp` by default), as its size is sent before its content; kubedock holds neither in memory, except a copy to a container that has not started when `--pre-archive` is on.

Copying data from a running container back to the client is supported as well, but only works if the running container has tar available (or when the copy helper is enabled, see below). Also be aware that copying data to a container will implicitly start the container. This is different compared to a real docker api, where a container can be in an unstarted state. To work around this, use a volume instead. Alternatively kubedock can be started with `--pre-archive`, which will convert copy statements of single files to configmaps when the container is not started yet. Each file gets a configmap of its own, so the 1MiB configmap size limit applies to each file separately; a container can have at most 10 pre-archived files by default (configurable with `--pre-archive-max-configmaps`). This will implicitly make the target file read-only, and may not work in all use-cases (hence it's not the default).

Copying files to and from a running container is done with `tar` (and `sh` to check if a path exists) inside the container. Images that don't contain these tools, such as distroless images or recent Elasticsearch images, will fail to copy files. To support these, start kubedock with `--enable-copy-helper`. This adds an init container to every pod, which copies the kubedock binary from the init image (`--initimage`) into an `emptyDir` volume that is mounted at `/.kubedock` in the container. Kubedock then uses this binary (`kubedock copy-helper`) to create and extract the archives, without depending on tools in the image. The init image needs to be a kubedock image for this to work (which is the default).

## Networking

Kubedock flattens all networking, which basically means that everything will run in the same namespace. This should be sufficient for most use-cases. Network aliases are supported. When a network alias is present, it will create a service exposing all ports that have been exposed by the container. If no ports are configured, kubedock is able to fetch ports that are exposed in the container image. To do this, kubedock should be started with the `--inspector` argument.

## Images

Kubedock implements the images API by tracking which images are requested. It is not able to actually build or import images. If kubedock is started with `--inspector`, kubedock will fetch configuration information about the image by calling external container registries. This configuration includes ports that are exposed by the container image itself, and improves network alias support. The registries should be configured by the client (for example by doing a `skopeo login`). By default images that are used are deployed with an `IfNotPresent` pull policy. This can be globally configured with the `--pull-policy` argument, and can be configured at container level by adding a label `com.joyrex2001.kubedock.pull-policy` to the container. Possible values are `never`, `always` and `ifnotpresent`.

## Docker API version

Kubedock reports docker API version 1.44, the highest version it implements. Clients use the lower of their own version and the one kubedock reports, and that version decides what they send: the docker cli for example only sends options that need a newer API when the reported version allows them. The reported version can be lowered with the `--docker-api-version` argument (or `SERVER_DOCKER_API_VERSION`), down to 1.25, to make clients use an older API. A client only goes down to a version it supports: the docker cli 29 goes down to 1.40, and keeps its own version when kubedock reports a lower one. This is useful to test clients against the API of an older docker, to keep the version an earlier kubedock reported after an upgrade, or to tell whether a problem is caused by what clients send at a newer version.

## Namespace locking

If multiple kubedocks are using the namespace, there may be collisions in network aliases. Since networks are flattened (see Networking), all network aliases will result in a Service with the name of the given network alias. To ensure tests don't fail because of these name collisions, kubedock can lock the namespace while it's running. When enabling this with the `--lock` argument, kubedock will create a lease called `kubedock-lock` in the namespace in which it tracks the current ownership.

## Resource requests and limits

By default containers are started without any resource request configuration. This can impact performance of the tests that are run in the containers. Setting resource requests (and limits) will allow better scheduling, and can improve the overall performance of the running containers. Global requests and limits can be set with `--request-cpu`, `--request-memory` and `--request-ephemeral-storage`, which take regular kubernetes resource request configurations as can be found in the [kubernetes documentation](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/). Limits are optional, and can be configured by appending `,limit`. For example, `--request-cpu 10m,1000m` will set a request of 10m cpu and a limit of 1000m cpu. Another example: `--request-memory 128Mi` sets a memory request of 128Mi, without a limit.

If the values should be configured specifically for a container, they can be configured by adding `com.joyrex2001.kubedock.request-cpu`, `com.joyrex2001.kubedock.request-memory` or `com.joyrex2001.kubedock.request-ephemeral-storage` labels to the container with their specific requests (and limits). The labels take precedence over the cli configuration.

If the container is started setting a maximum memory (equivalent to the Docker `--memory` option), the value is translated into the memory requests setting, without setting any value for limits. With `--memory-as-limit` it is used as the memory limit as well as the request. Without it, the container will inherit limits from the defined `LimitRange`, but this can cause issues in case the default `limits` value is lower than the memory specified for the container. To work around this issue you can use `--ignore-container-memory` that tells Kubedock to use the requests and limits from the global or label configuration.

## Node Selector

If you want to schedule the pods run by Kubedock to specific nodes, a node selector can be used. You can set the default value using `--node-selector`; pod-specific values can be configured by adding the `com.joyrex2001.kubedock.node-selector` label. Note that the format of the node selector is a comma-separated list of key-value pairs, e.g. `--node-selector=key1=value1[,key2=value2]`.

## Active deadline seconds

Sometimes you may want to specify an `activeDeadlineSeconds` for the pods run by Kubedock; this is useful in multi-tenant environments if you want the pods to use resources in the `terminating` quota (if `activeDeadlineSeconds` is not set, pods will use `notterminating` quota). You can set the default value using `--active-deadline-seconds`; pod-specific values can be configured by adding the `com.joyrex2001.kubedock.active-deadline-seconds` label.

## Pod template

The pods that are created by kubedock can be customized with additional configuration by providing a pod template with `--pod-template`. If this is provided, all pods that are created by kubedock will use the provided pod template as a base. If the template contains a containers definition, it will use the first entry in the list as a template for all containers kubedock adds to a pod (including sidecars and init containers). Note that volumes are ignored in these templates. Settings configured via the pod-template have the least precedence in case these can also be configured via other means (cli or labels).

## Kubernetes labels and annotations

Labels that are added to container images are added as annotations and labels to the created kubernetes pods. Additional labels and annotations can be added with the `--annotation` and `--label` cli arguments. Environment variables that start with `K8S_ANNOTATION_` and `K8S_LABEL_` will be added as a kubernetes annotation or label as well. For example `K8S_ANNOTATION_FOO` will create an annotation `foo` with the value of the environment variable. Note that annotations and labels added via environment variables or cli will not be processed by kubedock if they have a specific control function. For these occasions specific environment variables and cli arguments are present.

## Resources cleanup

Kubedock will dynamically create pods and services in the configured namespace. If kubedock is requested to delete a container, it will remove the pod and related services. Kubedock will also delete all the resources (services and pods) it created in the running instance before exiting (identified with the `kubedock.id` label).

### Automatic reaping

If a test fails and didn't clean up its started containers, these resources will remain in the namespace. To prevent unused pods, configmaps and services from lingering around, kubedock will automatically delete these resources. If these resources are owned by the current process, they will be removed if they are older than 60 minutes (default, configurable with `--reapmax`). If the resources have the label `kubedock=true`, but are not owned by the running process, it will delete them 15 minutes after the initial reap interval (in the default scenario; after 75 minutes).

Automatic reaping can be disabled entirely with `--reapmax=0`. This is useful when containers are expected to outlive any fixed age threshold — for example long-lived service containers managed by an external system that handles cleanup itself (such as namespace deletion). Internal bookkeeping (lingering exec records) is still cleaned, and `--prune-start` still works.

### Forced cleaning

The reaping of resources can also be enforced at startup. When kubedock is started with the `--prune-start` argument, it will delete all resources that have the label `kubedock=true`, before starting the API server. This includes resources that are created by other instances of kubedock.

## Docker-in-docker support

Kubedock detects if a docker-socket is bound, and will add a kubedock-sidecar providing this docker-socket to support docker-in-docker use-cases. The sidecar that will be deployed for these containers will proxy all api calls to the main kubedock. This behavior can be disabled with `--disable-dind`.

## Service Account RBAC

As a reference, the below role can be used to manage the permissions of the service account that is used to run kubedock in a cluster. The uncommented rules are the minimal permissions. Depending on use, the additional (commented) rules are required as well: `leases` for `--lock`, `pods/attach` to attach to a running container or with stdin (for example `docker run -i`), `pods/portforward` for `--port-forward`, and `persistentvolumeclaims` for `--named-volumes`.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: kubedock
  namespace: cicd
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["create", "get", "list", "delete", "watch"]
  - apiGroups: [""]
    resources: ["pods/log"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods/exec"]
    verbs: ["create"]
  - apiGroups: [""]
    resources: ["services"]
    verbs: ["create", "get", "list", "delete"]
  - apiGroups: [""]
    resources: ["configmaps"]
    verbs: ["create", "get", "list", "delete"]
## optional permissions (depending on kubedock use)
# - apiGroups: ["coordination.k8s.io"]
#   resources: ["leases"]
#   verbs: ["create", "get", "update"]
# - apiGroups: [""]
#   resources: ["pods/attach"]
#   verbs: ["create"]
# - apiGroups: [""]
#   resources: ["pods/portforward"]
#   verbs: ["create"]
# - apiGroups: [""]
#   resources: ["persistentvolumeclaims"]
#   verbs: ["create", "get", "list", "delete"]
```

# See also

* https://github.com/joyrex2001/kubedock
* https://hub.docker.com/r/joyrex2001/kubedock
