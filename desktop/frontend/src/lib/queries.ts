import { useEffect } from "react"
import { QueryClient, useInfiniteQuery, useQuery, useMutation } from "@tanstack/react-query"
import { create } from "zustand"
import { toast } from "sonner"
import type { AppState, Preferences, Profile, Profiles } from "@/types"
import { Service, onAppState } from "@/bridge"
import i18n from "@/i18n"
import { errorText } from "./format"

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: { staleTime: 15_000, retry: false, refetchOnReconnect: true },
    mutations: {
      retry: false,
      gcTime: 0,
      onError: (e) => {
        toast.error(i18n.t(errorText(e)))
      },
    },
  },
})

type UI = {
  editor: Profile | null | undefined
  edit: (p?: Profile | null) => void
  billID: string
  billRevision: string
  showBill: (id: string, revision?: string) => void
}
export const useUI = create<UI>((set) => ({
  editor: undefined,
  edit: (editor) => set({ editor }),
  billID: "",
  billRevision: "",
  showBill: (billID, billRevision = "") => set({ billID, billRevision }),
}))

export function useProfiles(watch = false) {
  const result = useQuery({
    queryKey: ["profiles"],
    queryFn: () => Service.Profiles(),
    refetchInterval: watch ? 15_000 : false,
    refetchOnWindowFocus: watch ? "always" : false,
  })
  const items = result.data?.profiles ?? []
  const current = result.error ? undefined : items.find((p) => p.name === result.data?.active_profile)
  return { ...result, items, current, revision: result.data?.revision ?? "", enabled: Boolean(current) }
}

export function acceptProfiles(p: Profiles) {
  queryClient.setQueryData(["profiles"], p)
  useUI.getState().showBill("")
  queryClient.removeQueries({ queryKey: ["remote"], type: "inactive" })
}
export const useSelect = () =>
  useMutation({ mutationFn: (name: string) => Service.Select(name), onSuccess: acceptProfiles })
export function useAccount(watch = false) {
  const { revision, enabled } = useProfiles()
  return useQuery({
    queryKey: ["remote", revision, "account"],
    queryFn: () => Service.Account(revision),
    enabled,
    refetchInterval: watch ? 60_000 : false,
  })
}
export function useBalance() {
  const { revision, enabled } = useProfiles()
  return useQuery({
    queryKey: ["remote", revision, "balance"],
    queryFn: () => Service.Balance(revision),
    enabled,
  })
}
export function useRequests(watch = true) {
  const { revision, enabled } = useProfiles()
  return useQuery({
    queryKey: ["remote", revision, "requests"],
    queryFn: () => Service.Requests(revision),
    enabled,
    refetchInterval: (q) =>
      watch &&
      q.state.data?.attempts?.some((a) => ["prepared", "dispatching", "streaming"].includes(a.state))
        ? 8_000
        : false,
  })
}
export function useLedger() {
  const { revision, enabled } = useProfiles()
  const q = useInfiniteQuery({
    queryKey: ["remote", revision, "ledger"],
    enabled,
    initialPageParam: "",
    queryFn: ({ pageParam }) => Service.Ledger(revision, pageParam),
    getNextPageParam: (last) => last.next_before_version || undefined,
  })
  return { ...q, entries: q.data?.pages.flatMap((p) => p.entries ?? []) ?? [] }
}

export const installationKey = (id: string) => ["installation", id] as const
export const runtimeKey = (id: string) => ["runtime", id] as const
export const useInstallation = (id: string) =>
  useQuery({ queryKey: installationKey(id), queryFn: () => Service.Installation(id), staleTime: 60_000 })
export const useDiagnostics = () =>
  useQuery({ queryKey: ["diagnostics"], queryFn: () => Service.Diagnostics() })
export const useAppState = (id: string) =>
  useQuery({ queryKey: runtimeKey(id), queryFn: () => Service.AppState(id), staleTime: 10_000 })
export const usePrefs = () =>
  useQuery({ queryKey: ["preferences"], queryFn: () => Service.Preferences(), staleTime: Infinity })
export const useSetPrefs = () =>
  useMutation({
    // A queued settings change must preserve a concurrent app selection.
    scope: { id: "preferences" },
    mutationFn: async (patch: Partial<Preferences>) => {
      const current =
        queryClient.getQueryData<Preferences>(["preferences"]) ?? (await Service.Preferences())
      const p = { ...current, ...patch }
      await Service.SavePreferences(p)
      return p
    },
    onSuccess: (p) => {
      queryClient.setQueryData(["preferences"], p)
    },
  })
export function useDesktopEvents() {
  const { data: p } = usePrefs()
  const { revision } = useProfiles(true)
  useEffect(
    () =>
      onAppState((state: AppState) => {
        const queryKey = runtimeKey(state.app_id)
        void queryClient.cancelQueries({ queryKey })
        queryClient.setQueryData(queryKey, state)
      }),
    [],
  )
  useEffect(() => {
    useUI.getState().showBill("")
    queryClient.removeQueries({
      predicate: (q) => q.queryKey[0] === "remote" && q.queryKey[1] !== revision,
    })
  }, [revision])
  useEffect(() => {
    if (!p) return
    document.documentElement.lang = p.language
    void i18n.changeLanguage(p.language)
    const media = window.matchMedia("(prefers-color-scheme: dark)")
    const apply = () =>
      document.documentElement.classList.toggle(
        "dark",
        p.theme === "dark" || (p.theme === "system" && media.matches),
      )
    apply()
    media.addEventListener("change", apply)
    return () => media.removeEventListener("change", apply)
  }, [p])
}
