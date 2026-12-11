# Console operations: resource governor, job queue and job log — technical-deep-dive

Source revision: e8606de658db375d2e9d544dc14083849ac0ec26. Trust: generated. Freshness: pinned source; run docs flows check for a later revision.

<!-- flowdocs:paragraph:341e75d03dbf155f5f3ab1d489b68617 -->
Declared members are listed below; generated call observations do not establish executed behavior\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:155; symbol: GovernorSettings; span SHA256: abc1dc8faca9781de3fb18b37fb9703e88f622dd772866977a585ed5dcf4a906.

<!-- flowdocs:paragraph:02de4eb5cf80c773ae13470ce4846487 -->
Declared member: source declares GovernorSettings; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:155; symbol: GovernorSettings; span SHA256: abc1dc8faca9781de3fb18b37fb9703e88f622dd772866977a585ed5dcf4a906.

<!-- flowdocs:paragraph:b4538694399c5df137f447fa3ea624c8 -->
Declared member: source declares GovernorStatus; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:88; symbol: GovernorStatus; span SHA256: 496b00b1c25867ad7e02c4822cc68276f9d3074e914ef2b250306333f2ab0ee5.

<!-- flowdocs:paragraph:5f6bf8565662d910369e29d712249e90 -->
Declared member: source declares JobLog; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:293; symbol: JobLog; span SHA256: c53f6010a3c1fff45b9c324256925c632aad2264683f1bcb7d7837493360ba4f.

<!-- flowdocs:paragraph:704c0bc1bfe2d4402e85fe1f23d1dd29 -->
Declared member: source declares JobQueue; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:538; symbol: JobQueue; span SHA256: fa897a9748b932ec5be05fe4cae936f8a35d0958e307d96494864093ec2140a7.

<!-- flowdocs:paragraph:c63def6a20cb9f855844f0b9abd3a604 -->
Declared member: source declares StatTile; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:69; symbol: StatTile; span SHA256: 426b1aba6edcbc0f829927dfbdc36dd94a4ddd7da341256bea83b6faa10c55fb.

<!-- flowdocs:paragraph:155be4902a0beb1e0edb2c70c0c0fc4a -->
Declared member: source declares isLive; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:64; symbol: isLive; span SHA256: 8e4f963aff0bff7ec127024d8e0cd0e56ef8e522f8cce8518302e7b049e62690.

<!-- flowdocs:paragraph:9b0c8e88498fd0eea42c3ca84b90c75b -->
Declared member: source declares statusTone; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/areas/console/sections/OperationsControls\.tsx:56; symbol: statusTone; span SHA256: 268e63d4691ce29825a25335520600508f4aa86cfdba29bae473d22f05a7e07c.

<!-- flowdocs:paragraph:52c002bd55dc95f3bd01e5dda5346f7d -->
Declared member: source declares CONSOLE\_CONFIG\_FIELDS; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:138; symbol: CONSOLE\_CONFIG\_FIELDS; span SHA256: 1e6558586379e8b9b9bb1cdc2beeb3005740ecdc36cacc6343128fdf0624f28a.

<!-- flowdocs:paragraph:dad9034739cc0922886930c999298000 -->
Declared member: source declares CONSOLE\_CONFIG\_QUERY; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:140; symbol: CONSOLE\_CONFIG\_QUERY; span SHA256: 807152d4b6fac63afa4aabcd9d0c39bf5450489c0dfe06a584dfdc9ce66b34a8.

<!-- flowdocs:paragraph:8a3e484b9bc8e87d5155f03d97e3509f -->
Declared member: source declares ConsoleConfigPatch; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:266; symbol: ConsoleConfigPatch; span SHA256: bb928d35d539663a8de47415fff2ece595fbc56665addb8b729d3ebd010264be.

<!-- flowdocs:paragraph:efcd02c8fdb8807179c236934feca6f5 -->
Declared member: source declares JOB\_CANCEL\_MUTATION; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:385; symbol: JOB\_CANCEL\_MUTATION; span SHA256: f812e8bd8b9257ac4b623692872690faf64729bbf33f7edfe0f0776491da779a.

<!-- flowdocs:paragraph:857799a0b03cfd599e12de9ba759e8e6 -->
Declared member: source declares JOB\_EVENTS\_QUERY; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:372; symbol: JOB\_EVENTS\_QUERY; span SHA256: aa8d53b8e13af30e798cb3eb8a0c0825f8162939af48e31a9fea20e095531ac1.

<!-- flowdocs:paragraph:8ccc5bebc20010827d54ae900954bf8d -->
Declared member: source declares JOB\_RETRY\_MUTATION; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:394; symbol: JOB\_RETRY\_MUTATION; span SHA256: 2d02c308738e06e82a972af1acbabb50576da86a4b84f7306f3525956bd3a320.

<!-- flowdocs:paragraph:54c4314d59fbf087ef175d2fbcadcfed -->
Declared member: source declares OPERATIONS\_GOVERNOR\_QUERY; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:357; symbol: OPERATIONS\_GOVERNOR\_QUERY; span SHA256: fbc3abb0686e13ecbc1a6c38e13b94db9d99a1aeec4660be0081b9c29c242f1c.

<!-- flowdocs:paragraph:37d363640b01add073e667137cccd0de -->
Declared member: source declares RUN\_EVENTS\_COMPACTION\_MUTATION; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:403; symbol: RUN\_EVENTS\_COMPACTION\_MUTATION; span SHA256: e245dec5e3d58cd0b62f75a7db61ec7f93ae761c6119b28443d02cdb8792e339.

<!-- flowdocs:paragraph:e689aa03857aa2415eb0293e30393b69 -->
Declared member: source declares SET\_CONSOLE\_CONFIG\_MUTATION; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:283; symbol: SET\_CONSOLE\_CONFIG\_MUTATION; span SHA256: 733470d6eb2269423f78de609c720f6e76cea0d6bbae0b9b8c7c0bb6bf3207b4.

<!-- flowdocs:paragraph:dc0f434c66ea1d01d1dd32aef87e4ab3 -->
Declared member: source declares cancelJob; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:389; symbol: cancelJob; span SHA256: 6dad4f556b1d71d1865efc973274e5b3d0b736187b0a5738bd5c04d9dfe5f8fa.

<!-- flowdocs:paragraph:3acab659c18aca6516c3c7bbf02f852c -->
Declared member: source declares fetchConsoleConfig; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:143; symbol: fetchConsoleConfig; span SHA256: 8dd3bd806c9c85460236240555998ab733acc75debb41fac0e0ab7e545350c68.

<!-- flowdocs:paragraph:d1c3a288b200eb64a9b581a4171e3e0b -->
Declared member: source declares fetchJobEvents; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:376; symbol: fetchJobEvents; span SHA256: cf2a0bf42a25c33a9e3f9adb68ec353c1876403bbee4d129ee204cc227d16026.

<!-- flowdocs:paragraph:4b3c85c4f89421535902227b23804260 -->
Declared member: source declares fetchOperationsGovernor; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:361; symbol: fetchOperationsGovernor; span SHA256: 5e974a6b1f6ca320aa62410df8ff09220fc51a4dca4042a7af3e5326899f455f.

<!-- flowdocs:paragraph:748bf7ad7007a58ef33f2409aa91efea -->
Declared member: source declares retryJob; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:398; symbol: retryJob; span SHA256: 067af1a5c4cb1b3ab22e990b1845f78d5acabd803a947bd2bda7c56020c86525.

<!-- flowdocs:paragraph:33ccbb4f58a21d994020839b2949a6ab -->
Declared member: source declares runEventsCompaction; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:407; symbol: runEventsCompaction; span SHA256: 12123e2009ab2ad2ba14f60874d0ffe4d2fa70dab2285007103325743e1682c8.

<!-- flowdocs:paragraph:140f942ac05d352378bc2adc242fbbe1 -->
Declared member: source declares setConsoleConfig; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/console\.ts:286; symbol: setConsoleConfig; span SHA256: 0eed1af2eab202efaef46289683c7d5a1392b5f4e27278154bb1cf6e90ab4615.

<!-- flowdocs:paragraph:1022c9c11c7ee4ef8d1a5511e11e9cc3 -->
Declared member: source declares JOBS\_QUERY; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/manage\.ts:578; symbol: JOBS\_QUERY; span SHA256: 10f1f3bacf7fbd455bf418c8503ff518f957a45ee1c80502a1ffd014086a0aad.

<!-- flowdocs:paragraph:126d0dddc3a149745eac5c3e3026920b -->
Declared member: source declares fetchJobs; membership is caller\-declared, not runtime evidence\.

Source: internal/web/app/src/lib/graphql/manage\.ts:582; symbol: fetchJobs; span SHA256: 84981ee21f1139b8d18ea75b74fdb61f6a726342170062d90fb00fab530ce0f4.

