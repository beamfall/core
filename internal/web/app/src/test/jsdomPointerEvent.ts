// Vitest setup file (CORE-4816): give the jsdom test environment a PointerEvent.
//
// jsdom does not implement PointerEvent. Base UI 1.7+ activates a focused
// button from the keyboard by dispatching a synthetic
// `new (ownerWindow(target).PointerEvent)("click", ...)`, which throws in jsdom
// and leaves keyboard-opened menus closed in tests. Browsers all ship
// PointerEvent, so this only fills a test-environment gap. The fill follows the
// PointerEventInit defaults from the Pointer Events spec and is skipped when
// the environment already provides the constructor.

const view = (globalThis as { jsdom?: { window: Window & typeof globalThis } }).jsdom?.window;

if (view && typeof view.PointerEvent !== "function") {
  class JsdomPointerEvent extends view.MouseEvent {
    readonly pointerId: number;
    readonly width: number;
    readonly height: number;
    readonly pressure: number;
    readonly tangentialPressure: number;
    readonly tiltX: number;
    readonly tiltY: number;
    readonly twist: number;
    readonly altitudeAngle: number;
    readonly azimuthAngle: number;
    readonly pointerType: string;
    readonly isPrimary: boolean;
    readonly persistentDeviceId: number;

    constructor(type: string, init: PointerEventInit = {}) {
      super(type, init);
      this.pointerId = init.pointerId ?? 0;
      this.width = init.width ?? 1;
      this.height = init.height ?? 1;
      this.pressure = init.pressure ?? 0;
      this.tangentialPressure = init.tangentialPressure ?? 0;
      this.tiltX = init.tiltX ?? 0;
      this.tiltY = init.tiltY ?? 0;
      this.twist = init.twist ?? 0;
      this.altitudeAngle = init.altitudeAngle ?? Math.PI / 2;
      this.azimuthAngle = init.azimuthAngle ?? 0;
      this.pointerType = init.pointerType ?? "";
      this.isPrimary = init.isPrimary ?? false;
      this.persistentDeviceId = 0;
    }

    getCoalescedEvents(): PointerEvent[] {
      return [];
    }

    getPredictedEvents(): PointerEvent[] {
      return [];
    }
  }

  for (const target of new Set<object>([view, globalThis])) {
    Object.defineProperty(target, "PointerEvent", {
      configurable: true,
      writable: true,
      value: JsdomPointerEvent,
    });
  }
}
