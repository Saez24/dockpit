import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';

export interface SysInfo { hostname: string; kernel: string; os: string; uptimeSec: number; load: string[]; cpuCount: number; }
export interface CpuSample { idle: number; total: number; }
export interface Disk { mount: string; device: string; fsType: string; totalBytes: number; freeBytes: number; }
export interface NetIface { name: string; rxBytes: number; txBytes: number; }
export interface Metrics {
  cpu: CpuSample;
  memory: { totalKB: number; availableKB: number; swapTotalKB: number; swapFreeKB: number };
  disks: Disk[];
  net: NetIface[];
}
export interface ContainerInfo {
  id: string; names: string[]; image: string; state: string; status: string;
  ports: { privatePort: number; publicPort?: number; type: string }[];
}
export type ContainerAction = 'start' | 'stop' | 'restart';
export interface ContainerStats { cpuPercent: number; memUsageBytes: number; memLimitBytes: number; }

@Injectable({ providedIn: 'root' })
export class ApiService {
  private http = inject(HttpClient);
  info = () => this.http.get<SysInfo>('/api/system/info');
  metrics = () => this.http.get<Metrics>('/api/system/metrics');
  containers = () => this.http.get<ContainerInfo[]>('/api/docker/containers');
  containerStats = (id: string) => this.http.get<ContainerStats>(`/api/docker/containers/${encodeURIComponent(id)}/stats`);
  containerAction = (id: string, action: ContainerAction) =>
    this.http.post<void>(`/api/docker/containers/${encodeURIComponent(id)}/${action}`, null);
}
