## 1. Server

- [x] 1.1 Store: `fields` sort over `SortFields`, blank trailing each key, letters on the first key
- [x] 1.2 Graph: `field:<name>` resolves a declared Media sort; undeclared or broken sorts refused
- [x] 1.3 Go tests: store ordering in both directions and letters; graph resolution and refusals

## 2. Release order

- [ ] 2.1 Repin plugin-sdk to v0.6.0 (`MediaSortSpec`) before landing
- [ ] 2.2 Karaoke declares Disc order on v0.6.0; core repins the karaoke plugin after it
