import type { Component } from 'vue'
import {
  AppstoreOutlined,
  CloudServerOutlined,
  ClusterOutlined,
  DashboardOutlined,
  KeyOutlined,
  LineChartOutlined,
  SettingOutlined,
} from '@ant-design/icons-vue'

// Icon names stored on seeded menu rows (internal/seed). Unknown names, for
// example on operator-created menus, render without an icon.
const menuIcons: Record<string, Component> = {
  dashboard: DashboardOutlined,
  'cloud-server': CloudServerOutlined,
  cluster: ClusterOutlined,
  appstore: AppstoreOutlined,
  'line-chart': LineChartOutlined,
  key: KeyOutlined,
  setting: SettingOutlined,
}

export function menuIcon(name: string | undefined): Component | undefined {
  return name ? menuIcons[name] : undefined
}
