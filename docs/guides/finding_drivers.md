<!--
Copyright 2026 Columnar Technologies Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
-->

# Finding Drivers

You can list the available drivers by running `dbc search`:

<!-- dbc-output: search -->
```console
$ dbc search
athena               An ADBC driver for Amazon Athena
bigquery             An ADBC driver for Google BigQuery developed by the ADBC Driver Foundry
chdb                 An embedded ADBC driver powered by ClickHouse
clickhouse           An ADBC driver for ClickHouse developed by ClickHouse, Inc.
databricks           An ADBC Driver for Databricks developed by the ADBC Driver Foundry
datafusion           An ADBC driver for Apache DataFusion developed by the ADBC Driver Foundry
duckdb               An ADBC driver for DuckDB developed by the DuckDB Foundation
exasol               An ADBC driver for Exasol developed by Exasol Labs
firebolt             An ADBC driver for Firebolt
flightsql            An ADBC driver for Apache Arrow Flight SQL developed under the Apache Software Foundation
kinetica             An ADBC driver for Kinetica developed by Kinetica DB, Inc.
mariadb              An ADBC Driver for MariaDB developed by the ADBC Driver Foundry
mssql                An ADBC driver for Microsoft SQL Server developed by Columnar
mysql                An ADBC Driver for MySQL developed by the ADBC Driver Foundry
oracle               An ADBC driver for Oracle Database developed by the ADBC Driver Foundry
postgresql           An ADBC driver for PostgreSQL developed under the Apache Software Foundation
quack                An ADBC driver for remote DuckDB via Quack
quixote              An ADBC driver for Quixote developed by Kenn Software, Inc.
redshift             An ADBC driver for Amazon Redshift developed by Columnar
snowflake            An ADBC driver for Snowflake developed under the Apache Software Foundation
spark                An ADBC driver for Apache Spark developed by the ADBC Driver Foundry
sqlite               An ADBC driver for SQLite developed under the Apache Software Foundation
trino                An ADBC Driver for Trino developed by the ADBC Driver Foundry
oracle     [private] An ADBC driver for Oracle Database developed by Columnar
teradata   [private] An ADBC driver for Teradata developed by Columnar
```
<!-- /dbc-output -->

!!! note

    The drivers listed above with the  `[private]` label require a license to use. See [Private Drivers](./private_drivers.md) to learn how to use these drivers.

## Finding a Specific Driver

You can filter the list of drivers by a pattern.
The pattern is treated as a regular expression using Go's [regexp/syntax](https://pkg.go.dev/regexp/syntax) syntax and is tested against the name, title, and description of the driver.

For example, you can find drivers with 'sql' in their name by running,

<!-- dbc-output: search sql -->
```console
$ dbc search sql
flightsql  An ADBC driver for Apache Arrow Flight SQL developed under the Apache Software Foundation
mssql      An ADBC driver for Microsoft SQL Server developed by Columnar
mysql      An ADBC Driver for MySQL developed by the ADBC Driver Foundry
postgresql An ADBC driver for PostgreSQL developed under the Apache Software Foundation
sqlite     An ADBC driver for SQLite developed under the Apache Software Foundation
```
<!-- /dbc-output -->

## Private Drivers

Some drivers in the `dbc search` output are marked with a `[private]` label:

```console
$ dbc search
...
teradata   [private] An ADBC driver for Teradata developed by Columnar
```

These drivers are hosted on Columnar's private [driver registry](../concepts/driver_registry.md) and require a license to use. See [Private Drivers](./private_drivers.md) to learn how to install and use them.

## Options

### Verbose

You can use the `--verbose` flag to show detailed information about each driver, including all versions that are available and which are installed.

<!-- dbc-output: search --verbose -->
```console
$ dbc search --verbose
• athena
   Title: ADBC Driver Foundry Driver for Amazon Athena
   Description: An ADBC driver for Amazon Athena
   License: Apache-2.0
   Available Versions:
    ╰── 0.1.1
• bigquery
   Title: ADBC Driver Foundry Driver for Google BigQuery
   Description: An ADBC driver for Google BigQuery developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 1.0.0
    ├── 1.10.0
    ├── 1.11.0
    ├── 1.11.2
    ├── 1.12.0
    ├── 1.12.1
    ├── 1.12.2
    ├── 1.13.0
    ├── 1.14.0
    ├── 1.14.1
    ├── 1.15.0
    ├── 1.16.0
    ╰── 1.17.0
• chdb
   Title: chDB Driver
   Description: An embedded ADBC driver powered by ClickHouse
   License: Apache-2.0
   Available Versions:
    ├── 26.7.0
    ├── 26.9.0
    ├── 26.11.1
    ╰── 26.12.0
• clickhouse
   Title: ClickHouse Driver
   Description: An ADBC driver for ClickHouse developed by ClickHouse, Inc.
   License: MIT OR Apache-2.0
   Available Versions:
    ├── 0.1.0
    ├── 0.1.1
    ╰── 0.1.2
• databricks
   Title: ADBC Driver Foundry Driver for Databricks
   Description: An ADBC Driver for Databricks developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.2
    ├── 0.1.3
    ├── 0.2.0
    ├── 0.3.0
    ├── 0.4.0
    ╰── 0.5.0
• datafusion
   Title: ADBC Driver Foundry Driver for Apache DataFusion
   Description: An ADBC driver for Apache DataFusion developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.24.1
    ├── 0.25.0
    ├── 0.26.0
    ├── 0.27.0
    ├── 0.28.0
    ├── 0.29.0
    ╰── 0.30.0
• duckdb
   Title: DuckDB Driver
   Description: An ADBC driver for DuckDB developed by the DuckDB Foundation
   License: MIT
   Available Versions:
    ├── 1.4.0
    ├── 1.4.1
    ├── 1.4.2
    ├── 1.4.3
    ├── 1.4.4
    ├── 1.4.5
    ├── 1.5.0
    ├── 1.5.1
    ├── 1.5.2
    ├── 1.5.3
    ├── 1.5.4
    ├── 1.5.5
    ├── 1.5.6
    ├── 2.0.0
    ╰── 2.0.1
• exasol
   Title: Exasol Driver
   Description: An ADBC driver for Exasol developed by Exasol Labs
   License: MIT
   Available Versions:
    ├── 0.6.3
    ├── 0.7.0
    ├── 0.9.0
    ├── 0.12.0
    ├── 0.12.6
    ├── 0.12.7
    ├── 0.13.0
    ├── 0.16.0
    ├── 0.31.0
    ├── 0.32.0
    ╰── 0.34.2
• firebolt
   Title: firebolt
   Description: An ADBC driver for Firebolt
   License: Apache-2.0
   Available Versions:
    ├── 0.2.0
    ╰── 0.3.1
• flightsql
   Title: ASF Apache Arrow Flight SQL Driver
   Description: An ADBC driver for Apache Arrow Flight SQL developed under the Apache Software Foundation
   License: Apache-2.0
   Available Versions:
    ├── 1.8.0
    ├── 1.9.0
    ├── 1.10.0
    ├── 1.11.0
    ├── 1.12.0
    ├── 1.12.1
    ├── 1.12.2
    ├── 1.13.0
    ├── 1.13.1
    ╰── 1.13.2
• kinetica
   Title: Kinetica ADBC Driver
   Description: An ADBC driver for Kinetica developed by Kinetica DB, Inc.
   License: Apache-2.0
   Available Versions:
    ├── 7.2.1
    ├── 7.2.2
    ╰── 7.2.3
• mariadb
   Title: ADBC Driver Foundry Driver for MariaDB
   Description: An ADBC Driver for MariaDB developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.6
    ╰── 0.2.0
• mssql
   Title: Columnar Microsoft SQL Server Driver
   Description: An ADBC driver for Microsoft SQL Server developed by Columnar
   License: LicenseRef-PBL
   Available Versions:
    ├── 1.0.0
    ├── 1.1.0
    ├── 1.2.0
    ├── 1.3.0
    ├── 1.3.1
    ├── 1.4.0
    ├── 1.4.1
    ├── 1.5.0
    ├── 1.6.0
    ├── 1.6.1
    ├── 1.6.2
    ├── 1.7.0
    ├── 1.7.1
    ├── 1.8.0
    ╰── 1.9.0
• mysql
   Title: ADBC Driver Foundry Driver for MySQL
   Description: An ADBC Driver for MySQL developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.0
    ├── 0.2.0
    ├── 0.3.0
    ├── 0.3.1
    ├── 0.4.0
    ├── 0.5.0
    ├── 0.6.0
    ├── 0.6.1
    ├── 0.7.0
    ├── 0.7.1
    ├── 0.8.0
    ╰── 0.9.0
• oracle
   Title: ADBC Driver Foundry Driver for Oracle Database
   Description: An ADBC driver for Oracle Database developed by the ADBC Driver Foundry
   License: UPL-1.0 OR Apache-2.0
   Available Versions:
    ╰── 0.7.1
• postgresql
   Title: ASF PostgreSQL Driver
   Description: An ADBC driver for PostgreSQL developed under the Apache Software Foundation
   License: Apache-2.0
   Available Versions:
    ├── 1.8.0
    ├── 1.9.0
    ├── 1.10.0
    ├── 1.11.0
    ├── 1.12.0
    ╰── 1.13.0
• quack
   Title: ADBC Driver for DuckDB Quack
   Description: An ADBC driver for remote DuckDB via Quack
   License: Apache-2.0
   Available Versions:
    ├── 0.1.0
    ╰── 0.1.1
• quixote
   Title: Quixote Driver
   Description: An ADBC driver for Quixote developed by Kenn Software, Inc.
   License: MIT
   Available Versions:
    ├── 0.5.1
    ├── 0.6.0
    ├── 0.7.0
    ╰── 0.8.0
• redshift
   Title: Columnar ADBC Driver for Amazon Redshift
   Description: An ADBC driver for Amazon Redshift developed by Columnar
   License: LicenseRef-PBL
   Available Versions:
    ├── 1.0.0
    ├── 1.1.0
    ├── 1.2.1
    ├── 1.3.0
    ├── 1.4.0
    ├── 1.5.0
    ├── 1.6.0
    ├── 1.7.0
    ├── 1.8.0
    ├── 1.8.1
    ├── 1.9.0
    ├── 1.10.0
    ╰── 1.11.0
• snowflake
   Title: ASF Snowflake Driver
   Description: An ADBC driver for Snowflake developed under the Apache Software Foundation
   License: Apache-2.0
   Available Versions:
    ├── 1.8.0
    ├── 1.9.0
    ├── 1.10.0
    ├── 1.10.1
    ├── 1.10.3
    ├── 1.11.0
    ├── 1.12.0
    ├── 1.13.0
    ├── 1.14.0
    ├── 1.15.0
    ├── 1.15.1
    ├── 1.16.0
    ╰── 1.17.0
• spark
   Title: ADBC Driver Foundry Driver for Apache Spark
   Description: An ADBC driver for Apache Spark developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.0
    ├── 0.2.0
    ├── 0.2.1
    ├── 0.2.2
    ├── 0.3.0
    ├── 0.4.0
    ╰── 0.5.0
• sqlite
   Title: ASF SQLite Driver
   Description: An ADBC driver for SQLite developed under the Apache Software Foundation
   License: Apache-2.0
   Available Versions:
    ├── 1.7.0
    ├── 1.8.0
    ├── 1.9.0
    ├── 1.10.0
    ├── 1.11.0
    ├── 1.12.0
    ╰── 1.13.0
• trino
   Title: ADBC Driver Foundry Driver for Trino
   Description: An ADBC Driver for Trino developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.0
    ├── 0.2.0
    ├── 0.3.0
    ├── 0.3.1
    ├── 0.4.0
    ├── 0.5.0
    ├── 0.5.1
    ├── 0.5.2
    ├── 0.5.3
    ├── 0.6.0
    ├── 0.6.1
    ├── 0.7.0
    ├── 0.8.0
    ╰── 0.9.0
• oracle [private]
   Title: Columnar ADBC Driver for Oracle Database
   Description: An ADBC driver for Oracle Database developed by Columnar
   License: LicenseRef-Columnar-Commercial
   Available Versions:
    ├── 0.4.4
    ├── 0.5.1
    ├── 0.6.0
    ├── 0.6.1
    ├── 0.6.2
    ├── 0.6.3
    ├── 0.6.4
    ╰── 0.7.0
• teradata [private]
   Title: Columnar ADBC Driver for Teradata
   Description: An ADBC driver for Teradata developed by Columnar
   License: LicenseRef-Columnar-Commercial
   Available Versions:
    ╰── 0.1.1
```
<!-- /dbc-output -->

### Pre-release Versions

{{ since_version('v0.2.0') }}

By default, `dbc search` hides pre-release versions from search results. Pre-release versions follow semantic versioning conventions and include version identifiers like `1.0.0-alpha.1`, `2.0.0-beta.3`, or `1.5.0-rc.1`.

To include pre-release versions in search results, use the `--pre` flag:

```console
$ dbc search --pre
```

Without `--pre`, `dbc search` will:

- Hide drivers that have exclusively pre-release versions (no stable versions), unless the driver is already installed
- Exclude pre-release versions from the available versions list

With `--pre`, `dbc search` will:

- Show drivers even if they have exclusively pre-release versions
- Include pre-release versions in the available versions list when using `--verbose`

For example, with `--pre --verbose`:

<!-- dbc-output: search --pre --verbose mysql -->
```console
$ dbc search --pre --verbose mysql
• mysql
   Title: ADBC Driver Foundry Driver for MySQL
   Description: An ADBC Driver for MySQL developed by the ADBC Driver Foundry
   License: Apache-2.0
   Available Versions:
    ├── 0.1.0
    ├── 0.2.0
    ├── 0.3.0
    ├── 0.3.1
    ├── 0.4.0
    ├── 0.5.0
    ├── 0.6.0
    ├── 0.6.1
    ├── 0.7.0
    ├── 0.7.1
    ├── 0.8.0
    ╰── 0.9.0
```
<!-- /dbc-output -->

!!! note
    Using the `--pre` flag with `dbc search` only affects the visibility of pre-release versions in search results. To actually install a pre-release version, you need to either use `--pre` with `dbc install` or use a version constraint that unambiguously references a pre-release (by including a pre-release suffix like `-beta.1`).
