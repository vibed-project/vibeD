---
sidebar_position: 10
title: Encrypt profiles at rest
---

# Encrypt profiles at rest

A [shared StewarD](shared-mode.md) keeps everyone's profile in Postgres.
Without encryption, anyone who gets the database, a dump, a backup or a
disk snapshot can read what people wrote. This guide turns on encryption
at rest. Afterwards the database alone reveals nothing people wrote, and
the master key stays outside it.

It does not hide profiles from whoever runs StewarD or holds the master
key, because StewarD has to read entries to answer agents. What stays
readable is listed under [What encryption covers](#what-encryption-covers).

Local mode is never encrypted by StewarD: its key would sit next to the
database. Use your operating system's disk encryption there (FileVault,
BitLocker, LUKS).

## Before you start

- A shared StewarD on Postgres, set up as in [Run shared mode](shared-mode.md)
  or [Deploy on Kubernetes](deploy-kubernetes.md).
- **Every replica runs the release with encryption** (0.3.0 or later).
  An older replica cannot read encrypted rows, so upgrade first, and set
  the key in a second rollout.
- A database backup.

## 1. Create the master key and keep a copy

The master key is 32 random bytes in base64, one line:

```sh
umask 077
openssl rand -base64 32 > steward-master-key
```

**Store a copy now**, somewhere that is not the database and not its
backups: a password manager, a vault, or a sealed envelope. Losing the
key loses every profile, and there is no recovery. A database backup
together with the key in one place protects nothing.

## 2. Give StewarD the key

**In the configuration file**, name the file:

```yaml
encryption:
  key_file: /etc/steward/encryption/steward-master-key
```

**With the Helm chart**, create a Secret and name it in the values:

```sh
kubectl -n steward create secret generic steward-encryption \
  --from-file=2026-12=steward-master-key
```

```yaml
encryption:
  existingSecret: steward-encryption
  key: "2026-12"
```

The key of the Secret is the file name StewarD sees. A name per key,
such as the month it was made, helps when you change it later.

## 3. Restart StewarD

Restart, or `helm upgrade`. The first start with a key encrypts
everything already stored, before it accepts requests:

```
level=INFO msg="encryption at rest is on" master_key=722446915755ad5a
level=INFO msg="encrypted stored profiles" owners=1 rows=2 data_keys_rewrapped=0
level=INFO msg="stewardd serving" mode=shared …
```

`master_key` is the key's id, never the key itself. Logs and errors name
keys by this id.

This takes a few seconds per 100,000 stored rows. If the pod is
restarted before it finishes, the next start continues where it
stopped. Users see the same profiles as before.

Before, the table held the text:

```
 category |  key   |                              value
----------+--------+-----------------------------------------------------------------
 context  | health | {"text":"Recovering from knee surgery; no meetings before 10."}
```

Now it holds ciphertext:

```
 category |  key   |                  value                   |          enc_key
----------+--------+------------------------------------------+----------------------------
 context  | health | f02FLUn55Hw9yd0TCEPkIhdIUuOsQYH2HvggDAqa | 01MAVSG2H1022GGEAQE7ZS3G20
```

From now on StewarD refuses to start without the key:

```
stewardd: encryption at rest: this database is encrypted; configure its master key
```

Encryption cannot be turned off again. Going back means restoring the
backup from before.

## 4. Remove the old plain text

Encrypting the rows does not erase older copies of them:

- **Dead rows in the tables.** Run `VACUUM FULL` on the tables with
  content once, at a quiet time. It locks them while it runs:

  ```sql
  VACUUM FULL entries, entry_versions, proposals, access_requests;
  ```

- **The write-ahead log** keeps the old text until Postgres reuses its
  files. So do WAL archives and replicas' logs, if you have them.
- **Backups made before** still hold everything in plain text. Delete
  them, or keep them as protected as you kept them so far.

## Change the master key

To replace the key, for example after someone who had it left, roll out
three changes, each to every replica:

1. **Add the new key** as an additional key. Nothing changes yet, but
   every replica can now read what the new key wraps.

   ```yaml
   encryption:
     key_file: /etc/steward/encryption/2026-12
     additional_key_files: [/etc/steward/encryption/2027-06]
   ```

   With Helm, add the new key to the Secret and list it in
   `encryption.additionalKeys: ["2027-06"]`.

2. **Swap them.** The new key becomes `key_file` (Helm: `encryption.key`),
   and the old one an additional key. At start, StewarD moves every data
   key to the new master key. Content is not rewritten:

   ```
   level=INFO msg="encryption at rest is on" master_key=8ef116c25dd90c19
   level=INFO msg="encrypted stored profiles" owners=2 rows=0 data_keys_rewrapped=2
   ```

3. **Remove the old key**, at least 10 minutes after the last replica
   started with step 2. If StewarD still needs it, it does not start
   and names it. Put it back and wait again:

   ```
   stewardd: encryption at rest: this database needs master keys that are not configured: 8ef116c25dd90c19
   ```

**Keep the old key** for as long as you keep database backups from
before the change. They can only be read with it.

## What encryption covers

| Encrypted | Readable in the database |
|---|---|
| Entry text, typed data and schemas, in every version | Scopes, categories, keys such as `tone` or `health`, sensitivity, source, versions and times |
| Agents' suggestions and the reasons they give | Which agent suggested what kind of change, and its status |
| Access requests' reasons | Agent names, keys (as hashes), grants, approval rules |
| | User names and teams, and the whole ledger, including purposes |

Each encrypted value is bound to its owner and its record. If someone
with write access to the database moves or changes it, the read fails
rather than return wrong content. They could still delete rows, or put
back an older version of the same entry. Exports are not encrypted:
they are the user's own copy.

How it works, in detail:
[ADR-0020](https://github.com/vibed-project/StewarD/blob/main/docs/adr/ADR-0020-encryption-at-rest.md)
and [spec/encryption.md](https://github.com/vibed-project/StewarD/blob/main/spec/encryption.md).
