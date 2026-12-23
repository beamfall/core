## ADDED Requirements

### Requirement: Bounded registry connection attempts
The registry transport SHALL bound resolution and all connection attempts by the earlier of the request deadline and the connection timeout. It SHALL validate all resolved addresses before connecting and divide the remaining connection time among remaining addresses in resolver order.

#### Scenario: A stalled first address has a reachable fallback
- **WHEN** the first validated address consumes its share of the connection budget
- **THEN** the transport attempts the next validated address within the original budget

#### Scenario: A blocked address accompanies a reachable one
- **WHEN** resolution includes a blocked address
- **THEN** the transport rejects the request before opening any connection

#### Scenario: First refresh times out
- **WHEN** a Store without a cached catalog times out and the operator retries
- **THEN** the Store verifies the new catalog with the original trust configuration
