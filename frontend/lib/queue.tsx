"use client";

import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  AddToQueue,
  CancelDownload,
  CancelAllDownloads,
  LogFrontend,
} from "@/lib/wails";
import type { Track } from "@/lib/wails";
import { useWailsEvent } from "@/lib/useWailsEvent";

export type JobStatus = "queued" | "downloading" | "done" | "cancelled" | "error";

export type TrackItem = {
  index: number;
  path: string;
  title: string;
  track: Track | null;
};

export type Job = {
  id: string;
  url: string;
  isPlaylist: boolean;
  status: JobStatus;
  percent: number;
  playlistInfo: { current: number; total: number } | null;
  tracks: TrackItem[];
  error: string;
  stopping: boolean;
};

type QueueContextValue = {
  jobs: Job[];
  addUrls: (urls: string[]) => Promise<void>;
  cancelJob: (id: string) => void;
  cancelAll: () => void;
  removeJob: (id: string) => void;
  clearFinished: () => void;
};

const QueueContext = createContext<QueueContextValue | null>(null);

export function isPlaylistUrl(url: string): boolean {
  return (
    url.includes("playlist?list=") ||
    (url.includes("list=") && !url.includes("watch?v="))
  );
}

export function isActive(status: JobStatus): boolean {
  return status === "queued" || status === "downloading";
}

function log(level: string, msg: string) {
  LogFrontend(level, msg).catch(() => {});
}

export function QueueProvider({ children }: { children: React.ReactNode }) {
  const [jobs, setJobs] = useState<Job[]>([]);
  const counter = useRef(0);

  const patchJob = useCallback((id: string, patch: (job: Job) => Job) => {
    setJobs((prev) => prev.map((j) => (j.id === id ? patch(j) : j)));
  }, []);

  const onStatus = useCallback(
    (payload: unknown) => {
      const { id, status, error } = payload as {
        id: string;
        status: JobStatus;
        error?: string;
      };
      if (status === "error") log("error", `download:status error (${id}): ${error}`);
      patchJob(id, (j) => ({
        ...j,
        status,
        error: error ?? "",
        stopping: false,
        percent: status === "done" ? 100 : j.percent,
      }));
    },
    [patchJob]
  );

  const onLog = useCallback(
    (payload: unknown) => {
      const { id, line } = payload as { id: string; line: string };
      const pct = line.match(/\[download\]\s+([\d.]+)%/);
      const item = line.match(/Downloading item (\d+) of (\d+)/);
      if (!pct && !item) return;
      patchJob(id, (j) => {
        let next = j;
        if (item) {
          next = {
            ...next,
            percent: 0,
            playlistInfo: {
              current: parseInt(item[1]),
              total: parseInt(item[2]),
            },
          };
        }
        if (pct) next = { ...next, percent: Math.round(parseFloat(pct[1])) };
        return next;
      });
    },
    [patchJob]
  );

  const onTrack = useCallback(
    (payload: unknown) => {
      const { jobId, path, title, track, index } = payload as {
        jobId: string;
        path: string;
        title: string;
        track: Track | null;
        index: number;
      };
      patchJob(jobId, (j) => {
        const item: TrackItem = { index, path, title, track };
        const existing = j.tracks.findIndex((t) => t.index === index);
        const tracks =
          existing !== -1
            ? j.tracks.map((t, i) => (i === existing ? item : t))
            : [...j.tracks, item].sort((a, b) => a.index - b.index);
        return { ...j, tracks };
      });
    },
    [patchJob]
  );

  useWailsEvent("download:status", onStatus);
  useWailsEvent("download:log", onLog);
  useWailsEvent("download:track", onTrack);

  const addUrls = useCallback(async (urls: string[]) => {
    if (urls.length === 0) return;
    const created: Job[] = urls.map((url) => {
      counter.current += 1;
      return {
        id: `job-${Date.now()}-${counter.current}`,
        url,
        isPlaylist: isPlaylistUrl(url),
        status: "queued",
        percent: 0,
        playlistInfo: null,
        tracks: [],
        error: "",
        stopping: false,
      };
    });
    setJobs((prev) => [...prev, ...created]);

    try {
      await AddToQueue(created.map((j) => ({ id: j.id, url: j.url })));
    } catch (e) {
      log("error", `AddToQueue failed: ${e}`);
      const ids = new Set(created.map((j) => j.id));
      setJobs((prev) =>
        prev.map((j) =>
          ids.has(j.id) ? { ...j, status: "error", error: String(e) } : j
        )
      );
    }
  }, []);

  const cancelJob = useCallback(
    (id: string) => {
      patchJob(id, (j) => ({ ...j, stopping: true }));
      CancelDownload(id).catch((e: unknown) => {
        log("error", `CancelDownload failed: ${e}`);
        patchJob(id, (j) => ({ ...j, stopping: false }));
      });
    },
    [patchJob]
  );

  const cancelAll = useCallback(() => {
    setJobs((prev) =>
      prev.map((j) => (isActive(j.status) ? { ...j, stopping: true } : j))
    );
    CancelAllDownloads().catch((e: unknown) => {
      log("error", `CancelAllDownloads failed: ${e}`);
    });
  }, []);

  const removeJob = useCallback((id: string) => {
    setJobs((prev) => prev.filter((j) => j.id !== id || isActive(j.status)));
  }, []);

  const clearFinished = useCallback(() => {
    setJobs((prev) => prev.filter((j) => isActive(j.status)));
  }, []);

  const value = useMemo(
    () => ({ jobs, addUrls, cancelJob, cancelAll, removeJob, clearFinished }),
    [jobs, addUrls, cancelJob, cancelAll, removeJob, clearFinished]
  );

  return <QueueContext.Provider value={value}>{children}</QueueContext.Provider>;
}

export function useQueue(): QueueContextValue {
  const ctx = useContext(QueueContext);
  if (!ctx) throw new Error("useQueue must be used inside QueueProvider");
  return ctx;
}
