# Replayor

replayor in xlayer.

summary container function:
1. init node from genesis
2. unwind to specific blocknumber
3. start  reth
4. start replayor

# First-time setup (required)

JWT secrets are never committed to this repository. Before the first run, generate one:

```
make jwt-secret    # generates ./jwt.txt (gitignored)
# or, to also create ./secret/jwt:
make initialize
```

Then set `ENGINE_API_SECRET` in `replayor.env` (from `replayor.env.example`) or
`replayor.docker.env` (from `replayor.docker.env.example`) to the value inside
`./jwt.txt` — it must match the JWT secret used by the execution client (reth/geth).
Without `ENGINE_API_SECRET`, `replayor.sh` exits with an explicit error instead of
falling back to a built-in secret.

# init node(optional)
```
cp reth.docker.env.example reth.docker.env
# configure your reth.docker.env
# mainly genesis.json rollup.json path need to configured
docker compose up node-init 
```

# start node reth 
```
# need to build op-reth:lastest images by using devnet script
# if need
cp reth.docker.env.example reth.docker.env
docker compose up -d node
```

# start replayor
```
cp replayor.docker.env.example replayor.docker.env
docker compose up -d replayor
```

# unwind(optional)

```
# stop the node
# configure reth.docker.env 
# mainly UNWIND_TO_BLOCK, for example UNWIND_TO_BLOCK=8596000
docker compose up node-unwind
```