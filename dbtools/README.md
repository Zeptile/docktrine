# docktrine-dbtools

[pgBackRest](https://pgbackrest.org) for [managed databases](../docs/databases.md),
as one static file that runs in the official PostgreSQL images, Debian or
Alpine. `archive_command` runs inside the database's container, so the tool
has to be there; this way that image stays as it is. Why pgBackRest:
[the trial](../docs/roadmap/managed-databases.md#the-trial-pgbackrest-and-wal-g).

The certificates of the public authorities come with it, for S3: PostgreSQL's
images have none.

The image does one thing: it copies both files to a directory. Docktrine runs
it on a node with the volume `docktrine-dbtools`, which each database mounts
read-only at `/opt/docktrine`. It's released with the same tags as Docktrine,
which uses the one of its own version. `DOCKTRINE_DBTOOLS_IMAGE` names
another, which nodes pull unless they have it.

    docker build -t docktrine-dbtools:dev dbtools
    dbtools/smoke-test.sh docktrine-dbtools:dev

The smoke test takes a snapshot of a real PostgreSQL and restores it.
