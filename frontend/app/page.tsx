"use client";

import { useState, useEffect } from "react";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Textarea } from "@/components/ui/textarea";
import { CheckDeps } from "@/lib/wails";
import { useQueue, isActive, isPlaylistUrl } from "@/lib/queue";
import type { Job, JobStatus, TrackItem } from "@/lib/queue";
import Image from "next/image";
import {
  Info,
  Settings,
  Bug,
  AlertTriangle,
  Music,
  Square,
  Tag,
  Pencil,
  X,
  ListPlus,
} from "lucide-react";
import { SettingsModal } from "@/components/SettingsModal";
import { AboutModal } from "@/components/AboutModal";
import { BugReportModal } from "@/components/BugReportModal";
import Link from "next/link";
import { useRouter } from "next/navigation";

function parseUrls(text: string): string[] {
  const seen = new Set<string>();
  for (const raw of text.split(/[\s,]+/)) {
    const url = raw.trim();
    if (/^https?:\/\//i.test(url)) seen.add(url);
  }
  return Array.from(seen);
}

const STATUS_LABEL: Record<JobStatus, string> = {
  queued: "Queued",
  downloading: "Downloading",
  done: "Done",
  cancelled: "Stopped",
  error: "Error",
};

function shortUrl(url: string): string {
  return url.replace(/^https?:\/\/(www\.)?/i, "");
}

function TrackRow({ item }: { item: TrackItem }) {
  const router = useRouter();

  function handleEdit() {
    const params = new URLSearchParams({
      path: item.path,
      title: item.track?.title ?? item.title,
    });
    router.push(`/metadata?${params.toString()}`);
  }

  return (
    <div className="flex items-center gap-3">
      {item.track?.coverUrl ? (
        <Image
          src={item.track.coverUrl}
          alt={item.track.album}
          width={44}
          height={44}
          className="rounded object-cover flex-shrink-0"
        />
      ) : (
        <div className="w-11 h-11 rounded bg-muted flex items-center justify-center flex-shrink-0">
          <Music size={16} className="text-muted-foreground" />
        </div>
      )}
      <div className="flex flex-col min-w-0 flex-1">
        <span className="font-medium text-sm truncate">
          {item.track?.title ?? item.title}
        </span>
        {item.track ? (
          <span className="text-xs text-muted-foreground truncate">
            {item.track.artist} · {item.track.album}
          </span>
        ) : (
          <span className="text-xs text-muted-foreground">No metadata found</span>
        )}
      </div>
      <Button
        variant="ghost"
        size="sm"
        onClick={handleEdit}
        className="h-7 px-2 gap-1 text-xs text-muted-foreground hover:text-foreground flex-shrink-0"
      >
        <Pencil size={11} />
        Edit
      </Button>
    </div>
  );
}

function JobCard({ job }: { job: Job }) {
  const { cancelJob, removeJob } = useQueue();
  const active = isActive(job.status);
  const badgeVariant =
    job.status === "error"
      ? "destructive"
      : job.status === "done"
      ? "outline"
      : "secondary";

  const progressLabel =
    job.status === "queued"
      ? "Waiting for a free slot..."
      : job.playlistInfo
      ? `Track ${job.playlistInfo.current} of ${job.playlistInfo.total}`
      : "Downloading...";

  return (
    <div className="flex flex-col gap-3 p-3 rounded-lg border border-border bg-accent/20">
      <div className="flex items-center gap-2">
        <div className="flex flex-col min-w-0 flex-1">
          <span className="text-xs text-muted-foreground truncate" title={job.url}>
            {job.isPlaylist ? "Playlist · " : ""}
            {shortUrl(job.url)}
          </span>
        </div>
        <Badge variant={badgeVariant}>{STATUS_LABEL[job.status]}</Badge>
        {active ? (
          <Button
            variant="outline"
            size="sm"
            onClick={() => cancelJob(job.id)}
            disabled={job.stopping}
            className="h-7 px-2.5 gap-1.5 text-xs"
          >
            <Square size={11} />
            {job.stopping ? "Stopping..." : job.status === "queued" ? "Remove" : "Stop"}
          </Button>
        ) : (
          <button
            onClick={() => removeJob(job.id)}
            className="text-muted-foreground hover:text-foreground transition-colors"
            title="Remove from list"
          >
            <X size={16} />
          </button>
        )}
      </div>

      {job.status === "downloading" && (
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-3">
            <span className="text-xs text-muted-foreground animate-pulse">
              {progressLabel}
            </span>
            {job.percent > 0 && (
              <span className="text-xs tabular-nums text-muted-foreground">
                {job.percent}%
              </span>
            )}
          </div>
          <div className="h-1 w-full rounded-full bg-muted overflow-hidden">
            <div
              className="h-full bg-primary transition-all duration-150 ease-linear"
              style={{ width: `${job.percent}%` }}
            />
          </div>
        </div>
      )}

      {job.status === "queued" && (
        <span className="text-xs text-muted-foreground">{progressLabel}</span>
      )}

      {job.status === "error" && (
        <p className="text-xs text-destructive break-words">
          {job.error || "Something went wrong. Check the log file for details."}
        </p>
      )}

      {job.tracks.length > 0 && (
        <div className="flex flex-col gap-3">
          {job.isPlaylist && (
            <span className="text-xs text-muted-foreground">
              {job.tracks.length}
              {job.playlistInfo ? ` of ${job.playlistInfo.total}` : ""} tagged
            </span>
          )}
          {job.tracks.map((t) => (
            <TrackRow key={t.index} item={t} />
          ))}
        </div>
      )}
    </div>
  );
}

export default function Home() {
  const { jobs, addUrls, cancelAll, clearFinished } = useQueue();
  const [input, setInput] = useState("");
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [aboutOpen, setAboutOpen] = useState(false);
  const [bugOpen, setBugOpen] = useState(false);
  const [missingDeps, setMissingDeps] = useState<string[]>([]);

  function refreshDeps() {
    CheckDeps()
      .then((status) => {
        const missing: string[] = [];
        if (!status.ytDlp) missing.push("yt-dlp");
        if (!status.ffmpeg) missing.push("ffmpeg");
        setMissingDeps(missing);
      })
      .catch(() => {});
  }

  useEffect(refreshDeps, []);

  function handleSettingsClose() {
    setSettingsOpen(false);
    refreshDeps();
  }

  const urls = parseUrls(input);
  const playlistCount = urls.filter(isPlaylistUrl).length;
  const activeCount = jobs.filter((j) => isActive(j.status)).length;
  const finishedCount = jobs.length - activeCount;

  function handleAdd() {
    if (urls.length === 0) return;
    setInput("");
    addUrls(urls);
  }

  return (
    <div className="min-h-screen bg-background text-foreground flex flex-col">
      {/* Header */}
      <div className="border-b border-border px-6 py-4 flex items-center justify-between">
        <span className="font-semibold tracking-tight">YT Music Downloader</span>
        <div className="flex items-center gap-4">
          <Link
            href="/metadata"
            className="text-muted-foreground hover:text-foreground transition-colors"
            title="Metadata fixer"
          >
            <Tag size={24} />
          </Link>
          <button
            onClick={() => setBugOpen(true)}
            className="text-muted-foreground hover:text-foreground transition-colors"
            title="Report a bug"
          >
            <Bug size={24} />
          </button>
          <button
            onClick={() => setSettingsOpen(true)}
            className="text-muted-foreground hover:text-foreground transition-colors"
            title="Settings"
          >
            <Settings size={24} />
          </button>
          <button
            onClick={() => setAboutOpen(true)}
            className="text-muted-foreground hover:text-foreground transition-colors"
            title="About"
          >
            <Info size={24} />
          </button>
        </div>
      </div>

      {/* Missing deps banner */}
      {missingDeps.length > 0 && (
        <div className="flex items-center gap-3 px-6 py-3 bg-destructive/10 border-b border-destructive/30 text-destructive">
          <AlertTriangle size={16} className="flex-shrink-0" />
          <span className="text-xs flex-1">
            Required dependencies missing:{" "}
            <span className="font-semibold">{missingDeps.join(", ")}</span>.
            Downloads will not work until they are installed.
          </span>
          <button
            onClick={() => setSettingsOpen(true)}
            className="text-xs underline underline-offset-2 hover:opacity-80 transition-opacity flex-shrink-0"
          >
            Install in Settings
          </button>
        </div>
      )}

      <div className="flex-1 flex flex-col gap-6 p-6 max-w-2xl mx-auto w-full">
        {/* URL input */}
        <div className="flex flex-col gap-2">
          <label className="text-xs text-muted-foreground">
            YouTube Music URLs — one per line{" "}
            {urls.length > 0 && (
              <span className="text-primary font-medium">
                — {urls.length} link{urls.length !== 1 ? "s" : ""}
                {playlistCount > 0 ? ` (${playlistCount} playlist)` : ""}
              </span>
            )}
          </label>
          <Textarea
            placeholder={
              "https://music.youtube.com/watch?v=...\nhttps://music.youtube.com/playlist?list=..."
            }
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) {
                e.preventDefault();
                handleAdd();
              }
            }}
            rows={3}
            className="text-sm font-mono resize-y max-h-48"
          />
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs text-muted-foreground">
              Ctrl+Enter to add · up to 3 downloads run at once
            </span>
            <Button onClick={handleAdd} disabled={urls.length === 0} className="gap-2">
              <ListPlus size={14} />
              Add to queue
            </Button>
          </div>
        </div>

        {/* Queue */}
        {jobs.length > 0 && (
          <div className="flex flex-col gap-3">
            <div className="flex items-center justify-between">
              <span className="text-xs text-muted-foreground">
                {activeCount > 0
                  ? `${activeCount} active · ${finishedCount} finished`
                  : `${finishedCount} finished`}
              </span>
              <div className="flex items-center gap-2">
                {activeCount > 0 && (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={cancelAll}
                    className="h-7 px-2.5 gap-1.5 text-xs"
                  >
                    <Square size={11} />
                    Stop all
                  </Button>
                )}
                {finishedCount > 0 && (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={clearFinished}
                    className="h-7 px-2.5 text-xs text-muted-foreground"
                  >
                    Clear finished
                  </Button>
                )}
              </div>
            </div>
            {jobs.map((job) => (
              <JobCard key={job.id} job={job} />
            ))}
          </div>
        )}
      </div>

      <SettingsModal open={settingsOpen} onClose={handleSettingsClose} />
      <AboutModal open={aboutOpen} onClose={() => setAboutOpen(false)} />
      <BugReportModal open={bugOpen} onClose={() => setBugOpen(false)} />
    </div>
  );
}
