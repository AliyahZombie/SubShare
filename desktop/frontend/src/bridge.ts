import { Events } from "@wailsio/runtime"
import type { AppState } from "@/types"
export { Service } from "@bindings/github.com/AliyahZombie/SubShare/internal/desktop"
export const onAppState = (listener: (s: AppState) => void) =>
  Events.On("native:state", (e) => listener(e.data))
