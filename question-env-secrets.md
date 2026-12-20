# Question: how should kubedock move container env out of the pod spec?

## The problem

`internal/backend/deploy.go` does `container.Env = tainr.GetEnvVar()`, so every environment
variable of a container ends up as plaintext in the pod spec. Anything that can `get pods` in
the namespace reads it. For mcpproxy this is real: the MCP containers it starts carry API keys.

The plan sketches a `secret://<name>/<key>` convention, but also notes that mcpproxy sends the
keys in plaintext today, so a convention the client does not use fixes nothing. Which route do
we take?

## Option A: a reference convention (client changes)

An env value of `secret://<name>/<key>` makes kubedock emit a `secretKeyRef` instead of a
literal value. The secret is created out of band (by the operator, or by CI), so the secret
value never crosses the docker API at all.

- Closes the hole completely: nothing sensitive in the pod spec, nothing in kubedock's memory.
- Useless until the client (mcpproxy, testcontainers, docker-compose `${VAR}`) sends a
  reference. Until then behaviour is unchanged, so it can be added first and used later.

## Option B: kubedock redacts what it is given (no client change)

Kubedock takes env values it considers sensitive, creates one Secret per container
(`<shortid>-env`), and emits `secretKeyRef` for those names.

- Works with unmodified clients, and with any image.
- Does not make the value private: it still travels to kubedock in plaintext, so the gain is
  "not readable by whoever can list pods", which is the actual complaint, but it is not
  end-to-end.
- Needs a rule for which names are sensitive. Candidates: a container label
  (`com.joyrex2001.kubedock.secret-env=TOKEN,OPENAI_API_KEY`), a kubedock flag with a name
  pattern (default `(?i)(token|secret|password|key|credential)`), or both. The pattern default
  is the one that helps mcpproxy without touching it; it also risks catching a name that only
  looks sensitive, which still works (the value lands in a Secret, the container sees the same
  value) - the failure mode is cosmetic.
- Needs RBAC on secrets, and needs the Secret in the cleanup paths (labeled with
  `kubedock.containerid` next to the configmaps, so `DeleteContainer`, `--prune-start` and the
  reaper remove it too).
- Careful with request logging: at high `--verbosity` kubedock logs request bodies, which is
  where the values arrive. Redacting the pod spec while logging the create request would move
  the leak rather than close it.

## Option C: both

A is the correct long-term shape, B is what helps today. They share the secret creation and
the cleanup wiring, so C costs little over B.

## What this does not touch

`--pre-archive` and single-file mounts already put file contents in configmaps (plaintext,
readable by anyone who can list configmaps), and image env from the registry is merged into the
container env before this. Moving only pod env to Secrets narrows the exposure without making
the namespace secret-free.

## Recommendation

Option C: implement B behind `--secret-env` (a name pattern, empty by default so nothing
changes for existing users), plus A as the value form whenever it appears. Then move mcpproxy
to send `secret://` references when convenient, and the plaintext path can stay unused.

Decision needed on: the default name pattern (or label-only), the secret name and whether to
put one secret per container or per key, and whether the reaper should collect orphaned
`*-env` secrets.
