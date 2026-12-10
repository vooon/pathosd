# MongoDB Check

Connects directly to one `mongod` or `mongos`, logs in when `user` is set and runs `hello`. It passes when the node's state matches `node_state` and, with `replica_set` set, the node reports that set name. The connection is direct: the check never discovers or follows the replica set, so the result always describes the node it was pointed at.

## Options

| Field | Default | Meaning |
|-------|---------|---------|
| `host` | VIP address | server address (IP or DNS name) |
| `port` | 27017 | server port |
| `node_state` | `any` | `any`, `primary` or `secondary`, see below |
| `replica_set` | | replica set name the node must report |
| `user`, `password` | | credentials, password via `%{VAR}`; omit both for an unauthenticated `hello` |
| `auth_source` | `admin` | database the user is defined in |
| `tls`, `tls_ca_cert`, `tls_insecure`, `tls_server_name` | | as for the HTTP check |

`node_state` against what the node reports:

| Node | `state` in details | `any` | `primary` | `secondary` |
|------|--------------------|-------|-----------|-------------|
| replica set primary | `primary` | pass | pass | fail |
| replica set secondary | `secondary` | pass | fail | pass |
| standalone `mongod` | `standalone` | pass | pass | fail |
| `mongos` | `mongos` | pass | pass | fail |
| arbiter | `arbiter` | fail | fail | fail |
| STARTUP, RECOVERING, ROLLBACK, removed, not initiated | `other` | fail | fail | fail |

`mongod` answers `hello` without authentication even when access control is on, so credentials are optional. Setting them makes the check also prove that logins work, which a node with a broken keyfile or an unreachable LDAP backend fails. The user needs no roles.

A fresh client is created for every probe, so connect, TLS and authentication are exercised each time. Details: state, whether the node is writable, the replica set name and the primary as this node sees it. With `detailed_metrics`: `pathosd_mongodb_writable` and `pathosd_mongodb_secondary`.

```json
{"state":"secondary","writable":false,"replica_set":"rs0","primary":"db1.example:27017"}
```

Requires MongoDB 4.4 or newer.

## Examples

### 1. Node is up and a healthy member

```yaml
vips:
  - name: mongodb
    prefix: 10.10.10.1/32
    check:
      type: mongodb
      interval: 5s
      timeout: 2s
      mongodb: {}
    policy:
      fail_action: withdraw
```

### 2. Write VIP that follows the primary

Every member runs pathosd with the same config; only the current primary announces. After a failover the new primary picks the prefix up within `rise` intervals.

```yaml
vips:
  - name: mongodb-rw
    prefix: 10.10.10.2/32
    check:
      type: mongodb
      interval: 2s
      timeout: 1s
      rise: 2
      fall: 2
      mongodb:
        host: 127.0.0.1
        node_state: primary
        replica_set: rs0
    policy:
      fail_action: withdraw
```

### 3. Read VIP on the secondaries

Announced by every secondary; routers spread readers over them with ECMP. A secondary that falls into RECOVERING drops out.

```yaml
vips:
  - name: mongodb-ro
    prefix: 10.10.10.3/32
    check:
      type: mongodb
      interval: 2s
      timeout: 1s
      rise: 3
      fall: 2
      mongodb:
        host: 127.0.0.1
        node_state: secondary
    policy:
      fail_action: withdraw
```

### 4. Read VIP that prefers secondaries but survives on the primary

Every member announces; a node that is not a secondary is pessimized instead of withdrawn, so the primary only attracts readers when no secondary is left. This also keeps a pessimized route on a member whose `mongod` is down, so use it only where the primary is always there to take over.

```yaml
vips:
  - name: mongodb-read-any
    prefix: 10.10.10.4/32
    check:
      type: mongodb
      interval: 2s
      timeout: 1s
      mongodb:
        host: 127.0.0.1
        node_state: secondary
    policy:
      fail_action: lower_priority
```

### 5. Authenticated over TLS with a private CA

```yaml
vips:
  - name: mongodb-secure
    prefix: 10.10.10.5/32
    check:
      type: mongodb
      interval: 5s
      timeout: 3s
      mongodb:
        tls: true
        tls_ca_cert: /etc/pathosd/mongodb-ca.crt
        tls_server_name: db1.example
        user: pathosd
        password: "%{MONGODB_PASSWORD}"
        auth_source: admin
        node_state: primary
    policy:
      fail_action: withdraw
```

### 6. mongos routers behind one anycast VIP

Each router host announces the prefix while its `mongos` answers.

```yaml
vips:
  - name: mongos
    prefix: 10.10.10.6/32
    check:
      type: mongodb
      interval: 2s
      timeout: 1s
      mongodb:
        host: 127.0.0.1
        port: 27017
    policy:
      fail_action: withdraw
```

## Pitfalls

- An unreachable node is reported only when `timeout` expires (`server selection error: context deadline exceeded`); the cause is the `Last error:` at the end of the detail. Keep `timeout` short on local checks.
- `node is other` means the member answers but is neither primary nor secondary; see `rs.status()` on the node.
- A `mongos` reports itself writable whether or not the shards behind it have primaries; this check covers the router process, not the cluster.
- The replica set name and primary address in details are cut to 128 bytes.
- `auth_source` is where the user is defined, usually `admin`, not the application database.
- Mutual TLS (client certificates) and mechanisms other than SCRAM are not supported.
