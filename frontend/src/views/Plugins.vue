<script setup lang="ts">
  import {
    ref,
    computed,
    onMounted,
    onUnmounted,
    onErrorCaptured,
    reactive,
    watch,
  } from 'vue';
  import {
    message,
    Card as ACard,
    Tabs as ATabs,
    TabPane as ATabPane,
    Input as AInput,
    Button as AButton,
    Table as ATable,
    Popconfirm as APopconfirm,
    Upload as AUpload,
    RadioGroup as ARadioGroup,
    Alert as AAlert,
    Drawer as ADrawer,
    Select as ASelect,
    Tag as ATag,
    Modal as AModal,
    Progress as AProgress,
    Dropdown as ADropdown,
    Menu as AMenu,
    MenuItem as AMenuItem,
  } from 'ant-design-vue';
  import {
    UploadOutlined,
    DeleteOutlined,
    PoweroffOutlined,
    SearchOutlined,
    ReloadOutlined,
    SettingOutlined,
    SyncOutlined,
    AppstoreAddOutlined,
    DownloadOutlined,
    CheckCircleOutlined,
    FileTextOutlined,
    DownOutlined,
  } from '@ant-design/icons-vue';
  import {
    api,
    ApiRequestError,
    type Plugin,
    type PluginExportProgress,
    type PluginExportDownloadProgress,
  } from '../services/api';
  import type { TablePaginationConfig } from 'ant-design-vue';
  import PluginConfigModal from '../components/PluginConfigModal.vue';
  import PluginDetailModal from '../components/PluginDetailModal.vue';
  import { useAuthStore } from '../stores/auth';
  import { formatBytes } from '../utils/format';

  const authStore = useAuthStore();
  const isMobile = ref(window.innerWidth < 768);

  const handleResize = () => {
    isMobile.value = window.innerWidth < 768;
  };

  onMounted(() => {
    fetchPlugins();
    window.addEventListener('resize', handleResize);
  });

  onUnmounted(() => {
    window.removeEventListener('resize', handleResize);
    stopStoreDownloadPolling();
    stopPluginExportPolling();
    pluginViewUnmounted = true;
    exportDownloadController?.abort();
    exportDownloadController = null;
  });

  interface StorePlugin {
    name: string;
    size: number;
    installed: boolean;
  }

  type StorePluginDownloadStatus = 'pending' | 'downloading' | 'completed' | 'failed' | 'cancelled';

  interface StorePluginDownloadProgress {
    name: string;
    repo: string;
    status: StorePluginDownloadStatus;
    downloaded: number;
    total: number;
    message: string;
  }

  const plugins = ref<Plugin[]>([]);
  const loading = ref(false);
  const uploading = ref(false);
  const pluginArchiveExtensions = ['.zip', '.7z', '.rar'];
  const maxPluginUploadBytes = 512 * 1024 * 1024;
  const activeTab = ref('enabled');
  const selectedRowKeys = ref<string[]>([]);
  const searchText = ref('');
  const filterText = ref('');
  const sourceFilter = ref<string[]>([]);

  const sourceOptions = [
    { label: '预设', value: 'panel' },
    { label: '商店', value: 'store' },
    { label: '上传', value: 'upload' },
  ];

  // Store variables
  const storeVisible = ref(false);
  const storeLoading = ref(false);
  const storePlugins = ref<StorePlugin[]>([]);
  const storeSearchText = ref('');
  const downloadProgress = ref<Record<string, StorePluginDownloadProgress>>({});
  const storeInstallFilter = ref<'all' | 'installed' | 'not-installed'>('all');
  let storeDownloadRefreshInterval: number | null = null;

  const defaultStoreRepo = 'LaoYutang/l4d2-plugins-store';
  const repoOptions = [{ label: '官方仓库', value: defaultStoreRepo }];
  const savedRepo = localStorage.getItem('l4d2_manager_plugin_repo');
  const customRepo = ref<string[]>(savedRepo ? [savedRepo] : []);

  watch(customRepo, (values) => {
    const repo = values[values.length - 1]?.trim() || '';
    if (values.length > 1 || (values[0] || '') !== repo) customRepo.value = repo ? [repo] : [];
    if (repo) localStorage.setItem('l4d2_manager_plugin_repo', repo);
    else localStorage.removeItem('l4d2_manager_plugin_repo');
  });

  // 表格浮层挂到 body，避免被固定列遮挡或滚动容器裁切。
  const getBody = () => document.body;

  const getModalContainer = () => document.body;

  const officialProxy = 'https://gh-proxy.laoyutang.cn/';
  const hongKongProxy = 'https://hk.gh-proxy.org/';
  const directChoice = 'direct';
  const proxyOptions = [
    { label: '官方镜像 laoyutang.cn（仅官方仓库）', value: officialProxy },
    { label: 'GitHub 直连', value: directChoice },
    { label: 'hk.gh-proxy.org', value: hongKongProxy },
    { label: 'v4.gh-proxy.org', value: 'https://v4.gh-proxy.org/' },
    { label: 'gh.acmsz.top', value: 'https://gh.acmsz.top/' },
    { label: 'ghproxy.io', value: 'https://ghproxy.io/' },
    { label: 'gh-proxy.com', value: 'https://gh-proxy.com/' },
    { label: 'ghproxy.net', value: 'https://ghproxy.net/' },
  ];

  const normalizeStoreProxy = (value: string) => {
    const input = value.trim();
    if (!input) return '';
    const url = /^https?:\/\//i.test(input) ? input : 'https://' + input;
    try {
      const parsed = new URL(url);
      if (parsed.hostname.toLowerCase().replace(/\.$/, '') === 'gh.llkk.cc') return '';
      if (parsed.protocol !== 'https:' || parsed.username || parsed.password) return '';
      return url;
    } catch {
      return '';
    }
  };

  const proxyStorageKey = 'l4d2_manager_plugin_proxy';
  const loadProxyPreference = () => {
    const saved = localStorage.getItem(proxyStorageKey);
    if (saved === null) return null;
    // Older clients persisted an empty string for a deliberate direct connection.
    if (saved === '' || saved === directChoice) return directChoice;
    const proxy = /^https:\/\/hk\.gh-proxy\.com\/?$/i.test(saved.trim())
      ? hongKongProxy
      : normalizeStoreProxy(saved);
    // Reset only retired root presets, preserving custom paths and ports.
    if (!proxy || /^https:\/\/(?:gh\.dpik\.top|ghfast\.top)\/?$/i.test(proxy)) {
      localStorage.removeItem(proxyStorageKey);
      return null;
    }
    if (proxy !== saved) localStorage.setItem(proxyStorageKey, proxy);
    return proxy;
  };

  const proxyPreference = ref<string | null>(loadProxyPreference());
  const selectedProxy = computed<string[]>({
    get: () => proxyPreference.value === null ? [] : [proxyPreference.value],
    set: (values) => {
      const raw = values[values.length - 1];
      if (!raw) {
        proxyPreference.value = null;
        localStorage.removeItem(proxyStorageKey);
        return;
      }
      const choice = raw === directChoice ? directChoice : normalizeStoreProxy(raw);
      if (!choice) {
        message.error('无效的 HTTPS 加速源');
        return;
      }
      proxyPreference.value = choice;
      localStorage.setItem(proxyStorageKey, choice);
    },
  });

  const configModalVisible = ref(false);
  const currentConfigPlugin = ref('');
  const showConfigButton = computed(() => authStore.isAuthenticated && !authStore.isMapUploader);
  const canConfigure = (plugin: Plugin) => showConfigButton.value &&
    plugin.status === 'enabled' && plugin.has_config && (
    authStore.isAdmin ? plugin.config_access === 'manage' :
      plugin.config_access === 'temporary' && plugin.type !== 'nut'
  );
  const configPlugin = computed(() => plugins.value.find(plugin =>
    plugin.name === currentConfigPlugin.value && canConfigure(plugin)));
  watch(configPlugin, plugin => {
    if (!plugin) configModalVisible.value = false;
  });
  const detailModalVisible = ref(false);
  const currentDetailPlugin = ref('');
  const currentDetailIsStore = ref(false);

  const exportProgressVisible = ref(false);
  const exportingPlugins = ref(false);
  const cancellingPluginExport = ref(false);
  const exportDownloaded = ref(false);
  const exportProgress = ref<PluginExportProgress | null>(null);
  const downloadingPlugins = ref(false);
  const exportDownloadProgress = ref<PluginExportDownloadProgress | null>(null);
  const exportDownloadError = ref('');
  const exportDownloadCancelled = ref(false);
  let pluginViewUnmounted = false;
  let exportDownloadController: AbortController | null = null;
  let exportProgressInterval: number | null = null;

  const presetModalVisible = ref(false);
  const presets = ref<any[]>([]);
  const selectedPreset = ref('');
  const applyingPreset = ref(false);
  const footerContainerRef = ref<HTMLElement | null>(null);

  const getPopupContainer = (trigger: HTMLElement) => {
    return footerContainerRef.value || trigger || document.body;
  };

  const openPresetModal = async () => {
    try {
      const data = await api.getPresets();
      presets.value = data || [];
      selectedPreset.value = '';
      presetModalVisible.value = true;
    } catch (error: any) {
      message.error('获取预设列表失败: ' + error.message);
    }
  };

  const confirmApplyPreset = async () => {
    if (!selectedPreset.value) {
      message.warning('请选择一个预设');
      return;
    }

    applyingPreset.value = true;
    try {
      await api.applyPreset(selectedPreset.value);
      message.success('预设应用成功');
      presetModalVisible.value = false;
      fetchPlugins();
    } catch (error: any) {
      message.error('应用预设失败: ' + error.message);
    } finally {
      applyingPreset.value = false;
    }
  };

  onErrorCaptured((err) => {
    console.error('Plugins.vue Error:', err);
    message.error('插件管理页面发生错误');
    return false;
  });

  const sourceLabel = (source: string) => {
    switch (source) {
      case 'store':
        return '商店';
      case 'upload':
        return '上传';
      default:
        return '预设';
    }
  };

  const sourceColor = (source: string) => {
    switch (source) {
      case 'store':
        return 'green';
      case 'upload':
        return 'orange';
      default:
        return 'blue';
    }
  };

  const enabledPlugins = computed(() =>
    plugins.value.filter((p) => p.status === 'enabled').sort((a, b) => a.name.localeCompare(b.name))
  );
  const disabledPlugins = computed(() =>
    plugins.value
      .filter((p) => p.status === 'disabled')
      .sort((a, b) => a.name.localeCompare(b.name))
  );

  const filteredDisabledPlugins = computed(() => {
    let list = disabledPlugins.value;
    if (sourceFilter.value.length > 0) {
      list = list.filter((p) => sourceFilter.value.includes(p.source));
    }
    if (!filterText.value) return list;
    const lower = filterText.value.toLowerCase();
    return list.filter(
      (p) =>
        p.name.toLowerCase().includes(lower) ||
        (p.description && p.description.toLowerCase().includes(lower))
    );
  });

  const filteredEnabledPlugins = computed(() => {
    let list = enabledPlugins.value;
    if (sourceFilter.value.length > 0) {
      list = list.filter((p) => sourceFilter.value.includes(p.source));
    }
    if (!filterText.value) return list;
    const lower = filterText.value.toLowerCase();
    return list.filter(
      (p) =>
        p.name.toLowerCase().includes(lower) ||
        (p.description && p.description.toLowerCase().includes(lower))
    );
  });

  let pluginListRequest = 0;
  const fetchPlugins = async () => {
    const request = ++pluginListRequest;
    loading.value = true;
    try {
      const list = await api.getPlugins();
      if (request === pluginListRequest && !pluginViewUnmounted) plugins.value = list;
    } catch (error: any) {
      if (request === pluginListRequest && !pluginViewUnmounted) {
        message.error('加载插件失败: ' + error.message);
      }
    } finally {
      if (request === pluginListRequest) loading.value = false;
    }
  };

  // 插件配置权限由当前会话的列表给出，切换身份时不可沿用旧列表。
  watch(() => [authStore.role, authStore.password, authStore.isAuthenticated], () => {
    currentConfigPlugin.value = '';
    configModalVisible.value = false;
    plugins.value = [];
    if (authStore.isAuthenticated && !authStore.isMapUploader) void fetchPlugins();
    else pluginListRequest++;
  });

  const uploadPlugins = async (files: File[]) => {
    const hide = message.loading(`正在上传 ${files.length} 个插件包...`, 0);
    uploading.value = true;
    try {
      await api.uploadPlugin(files);
      message.success(`已上传 ${files.length} 个插件包`);
    } catch (error: any) {
      message.error('上传失败: ' + error.message);
    } finally {
      uploading.value = false;
      hide();
      // 同一次选择的压缩包各自入库，报错时也可能有部分上传成功。
      if (!pluginViewUnmounted) {
        fetchPlugins();
        if (storeVisible.value) fetchStorePlugins();
      }
    }
  };

  const reportUnsupportedArchive = () => {
    message.error('已跳过不支持的文件，请选择 .zip、.7z 或 .rar 插件包');
  };

  const handleUpload = (file: File, selection: File[]) => {
    // beforeUpload 会按文件逐个触发，每次选择只提交一次。
    if (file === selection[0] && !uploading.value) {
      const files = selection.filter(({ name }) =>
        pluginArchiveExtensions.some(ext => name.toLowerCase().endsWith(ext))
      );
      if (files.length !== selection.length) reportUnsupportedArchive();
      if (files.reduce((total, item) => total + item.size, 0) > maxPluginUploadBytes) {
        message.error('每次上传的插件包合计不能超过 512 MiB，请分批上传或减小压缩包');
      } else if (files.length) {
        uploadPlugins(files);
      }
    }
    return AUpload.LIST_IGNORE;
  };

  const isPluginExportActive = computed(() => {
    const status = exportProgress.value?.status;
    return status === 'pending' || status === 'compressing';
  });

  const exportPercent = computed(() => {
    const progress = exportProgress.value;
    if (!progress) return 0;
    if (progress.status === 'completed') return 100;
    if (progress.total <= 0) return 0;
    return Math.min(99, Math.floor((progress.processed / progress.total) * 100));
  });

  const exportProgressStatus = computed(() => {
    const status = exportProgress.value?.status;
    if (status === 'completed') return 'success';
    if (status === 'failed') return 'exception';
    if (status === 'cancelled') return 'normal';
    return 'active';
  });

  const exportProgressText = computed(() => {
    const progress = exportProgress.value;
    if (!progress) return '准备导出插件...';
    if (progress.total <= 0) return progress.message || '正在扫描插件文件...';
    return `${progress.message || '正在压缩插件文件'} (${progress.processed}/${progress.total})`;
  });

  const exportDownloadStatus = computed(() => {
    if (exportDownloadError.value) return 'exception';
    if (exportDownloaded.value) return 'success';
    if (exportDownloadCancelled.value) return 'normal';
    return 'active';
  });

  const exportDownloadText = computed(() => {
    const progress = exportDownloadProgress.value;
    if (!progress) return '';
    const loaded = formatBytes(progress.loaded);
    if (exportDownloadCancelled.value) return `下载已取消，已下载 ${loaded}`;
    if (exportDownloadError.value) return `下载失败，已下载 ${loaded}`;
    if (exportDownloaded.value) return `下载完成 (${loaded})，请在浏览器中保存文件`;
    if (progress.loaded === 0 && progress.total === null) return '正在连接服务器，准备下载...';
    const size = progress.total === null ? `${loaded}（总大小未知）` : `${loaded} / ${formatBytes(progress.total)}`;
    return `已下载 ${size} · 平均速度 ${progress.speed}`;
  });

  const stopPluginExportPolling = () => {
    if (exportProgressInterval) {
      clearInterval(exportProgressInterval);
      exportProgressInterval = null;
    }
  };

  const downloadCompletedPluginExport = async (taskId: string) => {
    if (pluginViewUnmounted || exportDownloaded.value || downloadingPlugins.value) return;
    const controller = new AbortController();
    exportDownloadController = controller;
    downloadingPlugins.value = true;
    stopPluginExportPolling();

    try {
      await api.downloadExportedPlugins(
        taskId,
        (progress) => {
          if (exportDownloadController === controller) {
            exportDownloadProgress.value = progress;
          }
        },
        controller.signal
      );
      if (exportDownloadController !== controller) return;
      exportDownloaded.value = true;
      message.success('插件下载完成，请在浏览器中保存文件');
    } catch (error: any) {
      if (controller.signal.aborted || exportDownloadController !== controller) return;
      exportDownloadError.value = error.message || '下载导出文件失败';
      message.error('下载导出文件失败: ' + exportDownloadError.value);
    } finally {
      if (exportDownloadController === controller) {
        exportDownloadController = null;
        downloadingPlugins.value = false;
        exportingPlugins.value = false;
      }
    }
  };

  let loadingPluginExportStatus = false;
  const loadPluginExportStatus = async () => {
    if (loadingPluginExportStatus) return;
    const taskId = exportProgress.value?.task_id;
    if (!taskId) return;

    loadingPluginExportStatus = true;
    try {
      const progress = await api.getExportAllPluginsStatus(taskId);
      if (
        pluginViewUnmounted ||
        exportProgress.value?.task_id !== taskId ||
        !isPluginExportActive.value ||
        cancellingPluginExport.value
      ) return;
      exportProgress.value = progress;

      if (progress.status === 'completed') {
        await downloadCompletedPluginExport(progress.task_id);
      } else if (progress.status === 'failed') {
        stopPluginExportPolling();
        exportingPlugins.value = false;
        message.error('导出插件失败: ' + (progress.message || '未知错误'));
      } else if (progress.status === 'cancelled') {
        stopPluginExportPolling();
        exportingPlugins.value = false;
        message.info('插件导出已取消');
      }
    } catch (error: any) {
      if (pluginViewUnmounted) return;
      stopPluginExportPolling();
      exportingPlugins.value = false;
      message.error('获取导出进度失败: ' + error.message);
    } finally {
      loadingPluginExportStatus = false;
    }
  };

  const startPluginExportPolling = () => {
    if (exportProgressInterval) return;
    exportProgressInterval = window.setInterval(loadPluginExportStatus, 1000);
  };

  const handleExportAllPlugins = async () => {
    if (exportingPlugins.value) return;

    exportingPlugins.value = true;
    exportDownloaded.value = false;
    exportDownloadProgress.value = null;
    exportDownloadError.value = '';
    exportDownloadCancelled.value = false;
    exportProgressVisible.value = true;
    exportProgress.value = {
      task_id: '',
      status: 'pending',
      processed: 0,
      total: 0,
      message: '正在扫描插件文件...',
    };

    try {
      const progress = await api.startExportAllPlugins();
      if (pluginViewUnmounted) return;
      exportProgress.value = progress;

      if (progress.status === 'completed') {
        await downloadCompletedPluginExport(progress.task_id);
      } else if (progress.status === 'failed') {
        exportingPlugins.value = false;
        message.error('导出插件失败: ' + (progress.message || '未知错误'));
      } else {
        startPluginExportPolling();
      }
    } catch (error: any) {
      if (pluginViewUnmounted) return;
      exportingPlugins.value = false;
      exportProgress.value = {
        task_id: '',
        status: 'failed',
        processed: 0,
        total: 0,
        message: error.message || '启动导出失败',
      };
      message.error('启动导出失败: ' + error.message);
    }
  };

  const cancelPluginExport = async (closeAfterCancel: boolean = false) => {
    if (downloadingPlugins.value) {
      exportDownloadCancelled.value = true;
      exportDownloadController?.abort();
      message.info('插件下载已取消');
      if (closeAfterCancel) exportProgressVisible.value = false;
      return;
    }
    const taskId = exportProgress.value?.task_id;
    if (!taskId || !isPluginExportActive.value) {
      exportProgressVisible.value = false;
      return;
    }

    cancellingPluginExport.value = true;
    stopPluginExportPolling();
    try {
      const progress = await api.cancelExportAllPlugins(taskId);
      exportProgress.value = progress;
      message.info('插件导出已取消');
    } catch (error: any) {
      message.error('取消导出失败: ' + error.message);
    } finally {
      exportingPlugins.value = false;
      cancellingPluginExport.value = false;
      if (closeAfterCancel) {
        exportProgressVisible.value = false;
      }
    }
  };

  const handleExportModalCancel = () => {
    if (isPluginExportActive.value || downloadingPlugins.value) {
      cancelPluginExport(true);
    } else {
      exportProgressVisible.value = false;
    }
  };

  const togglePlugin = async (plugin: Plugin) => {
    const actionText = plugin.status === 'enabled' ? '禁用' : '启用';
    const hide = message.loading(`正在${actionText}插件...`, 0);

    try {
      if (plugin.status === 'enabled') {
        await api.disablePlugin(plugin.name);
      } else {
        await api.enablePlugin(plugin.name);
      }
      message.success(`插件${actionText}成功${plugin.type === 'nut' ? '，请重启游戏服务器使脚本变更生效' : ''}`);
      fetchPlugins();
    } catch (error: any) {
      message.error(`${actionText}插件失败: ` + error.message);
    } finally {
      hide();
    }
  };

  const hotTogglePlugin = (plugin: Plugin) => {
    const actionText = plugin.status === 'enabled' ? '禁用并立即卸载 smx' : '启用并立即加载 smx';

    AModal.confirm({
      title: `确定要${actionText}吗？`,
      okText: '确定',
      cancelText: '取消',
      onOk: async () => {
        const hide = message.loading(`正在${actionText}...`, 0);
        try {
          if (plugin.status === 'enabled') {
            await api.disableAndUnloadPlugin(plugin.name);
          } else {
            await api.enableAndLoadPlugin(plugin.name);
          }
          message.success(`插件${actionText}成功`);
          fetchPlugins();
        } catch (error: any) {
          if (
            error instanceof ApiRequestError &&
            ['plugin_result_unknown', 'plugin_operation_busy'].includes(error.code)
          ) {
            message.warning(error.message);
          } else {
            message.error(`${actionText}失败: ` + error.message);
          }
          fetchPlugins();
        } finally {
          hide();
        }
      },
    });
  };

  const loadPluginImmediately = (plugin: Plugin) => {
    AModal.confirm({
      title: '确定要立即加载这个插件吗？',
      okText: '确定',
      cancelText: '取消',
      onOk: async () => {
        const hide = message.loading('正在立即加载插件...', 0);
        try {
          await api.loadPlugin(plugin.name);
          message.success('插件立即加载成功');
        } catch (error: any) {
          if (
            error instanceof ApiRequestError &&
            ['plugin_result_unknown', 'plugin_operation_busy'].includes(error.code)
          ) {
            message.warning(error.message);
          } else {
            message.error('立即加载插件失败: ' + error.message);
          }
        } finally {
          hide();
        }
      },
    });
  };

  const reloadPluginImmediately = (plugin: Plugin) => {
    AModal.confirm({
      title: '确定要立即重载这个插件吗？',
      okText: '确定',
      cancelText: '取消',
      onOk: async () => {
        const hide = message.loading('正在立即重载插件...', 0);
        try {
          await api.reloadPlugin(plugin.name);
          message.success('插件立即重载成功');
        } catch (error: any) {
          message.error('立即重载插件失败: ' + error.message);
        } finally {
          hide();
        }
      },
    });
  };

  const unloadPluginImmediately = (plugin: Plugin) => {
    AModal.confirm({
      title: '确定要立即卸载这个插件吗？',
      okText: '确定',
      cancelText: '取消',
      onOk: async () => {
        const hide = message.loading('正在立即卸载插件...', 0);
        try {
          await api.unloadPlugin(plugin.name);
          message.success('插件立即卸载成功');
        } catch (error: any) {
          message.error('立即卸载插件失败: ' + error.message);
        } finally {
          hide();
        }
      },
    });
  };

  const deletePlugin = async (plugin: Plugin) => {
    if (plugin.status === 'enabled') {
      message.warning('请先禁用插件');
      return;
    }

    const hide = message.loading('正在删除插件...', 0);
    try {
      await api.deletePlugin(plugin.name);
      message.success('插件删除成功');
      fetchPlugins();
    } catch (error: any) {
      message.error('删除插件失败: ' + error.message);
    } finally {
      hide();
    }
  };

  const handleSearch = () => {
    filterText.value = searchText.value;
  };

  const handleReset = () => {
    searchText.value = '';
    filterText.value = '';
    sourceFilter.value = [];
  };

  const openStore = () => {
    storeVisible.value = true;
  };

  const normalizeStoreRepo = (repo = '') =>
    !repo || repo.toLowerCase() === defaultStoreRepo.toLowerCase() ? defaultStoreRepo : repo;

  const getCurrentStoreRepo = () => normalizeStoreRepo(customRepo.value[customRepo.value.length - 1]?.trim());
  const isOfficialRepo = computed(() => getCurrentStoreRepo() === defaultStoreRepo);
  const getCurrentStoreProxy = () => {
    const choice = proxyPreference.value;
    if (choice === null) return isOfficialRepo.value ? officialProxy : '';
    return choice === directChoice ? '' : choice;
  };
  const incompatibleProxy = computed(() => {
    const proxy = getCurrentStoreProxy();
    return !isOfficialRepo.value && !!proxy &&
      new URL(proxy).hostname.toLowerCase().replace(/\.$/, '') === 'gh-proxy.laoyutang.cn';
  });

  let storeListRequest = 0;
  const fetchStorePlugins = async (forceRefresh = false) => {
    const request = ++storeListRequest;
    const repo = getCurrentStoreRepo();
    const proxy = getCurrentStoreProxy();
    if (incompatibleProxy.value) {
      storeLoading.value = false;
      return;
    }
    storeLoading.value = true;
    try {
      const list = await api.getStorePlugins(forceRefresh, proxy, repo);
      if (request !== storeListRequest || pluginViewUnmounted) return;
      storePlugins.value = list;
    } catch (error: any) {
      if (request === storeListRequest && !pluginViewUnmounted) {
        message.error('获取商店列表失败: ' + error.message);
      }
    } finally {
      if (request === storeListRequest) storeLoading.value = false;
    }
  };

  watch([getCurrentStoreRepo, getCurrentStoreProxy], () => {
    ++storeListRequest;
    storePlugins.value = [];
    storePagination.current = 1;
    if (currentDetailIsStore.value) detailModalVisible.value = false;
    if (storeVisible.value) {
      fetchStorePlugins();
      startStoreDownloadPolling();
    }
  });

  const getDownloadProgressKey = (name: string, repo: string = getCurrentStoreRepo()) => {
    return `${normalizeStoreRepo(repo)}\n${name}`;
  };

  const isActiveDownloadStatus = (status?: StorePluginDownloadStatus) => {
    return status === 'pending' || status === 'downloading';
  };

  const getPluginDownloadProgress = (plugin: StorePlugin) => {
    return downloadProgress.value[getDownloadProgressKey(plugin.name)];
  };

  const isStoreDownloadActive = (plugin: StorePlugin) => {
    return isActiveDownloadStatus(getPluginDownloadProgress(plugin)?.status);
  };

  const getStoreDownloadBytes = (plugin: StorePlugin) => {
    const progress = getPluginDownloadProgress(plugin);
    return progress ? `${progress.downloaded} / ${progress.total} B` : '';
  };

  const getStoreDownloadLabel = (plugin: StorePlugin) => {
    const progress = getPluginDownloadProgress(plugin);
    if (!progress) return '下载';
    if (progress.status === 'pending') return '等待下载';
    if (progress.message && progress.message !== '下载中') return progress.message;
    return `${formatBytes(progress.downloaded)} / ${formatBytes(progress.total)}`;
  };

  const hasActiveStoreDownloads = () => {
    return Object.values(downloadProgress.value).some((progress) =>
      isActiveDownloadStatus(progress.status)
    );
  };

  const stopStoreDownloadPolling = () => {
    if (storeDownloadRefreshInterval) {
      clearInterval(storeDownloadRefreshInterval);
      storeDownloadRefreshInterval = null;
    }
  };

  const startingDownloads = new Set<string>();
  const pollingRepos = new Set<string>();
  const loadStoreDownloadStatus = async (repo: string) => {
    if (pollingRepos.has(repo)) return;
    pollingRepos.add(repo);
    const before = { ...downloadProgress.value };
    try {
      const tasks = (await api.getStorePluginDownloadStatus(repo)) as StorePluginDownloadProgress[];
      if (pluginViewUnmounted) return;
      const seen = new Set<string>();
      for (const task of tasks) {
        const key = getDownloadProgressKey(task.name, task.repo);
        seen.add(key);
        if (startingDownloads.has(key) || before[key] !== downloadProgress.value[key]) continue;
        if (isActiveDownloadStatus(task.status)) {
          downloadProgress.value[key] = task;
          continue;
        }
        if (!before[key]) continue;
        delete downloadProgress.value[key];
        if (task.status === 'completed') {
          message.success(`插件 ${task.name} 下载成功`);
          fetchPlugins();
          if (storeVisible.value) fetchStorePlugins();
        } else if (task.status === 'failed') {
          message.error(`插件 ${task.name} 下载失败: ${task.message || '未知错误'}`);
        } else if (task.status === 'cancelled') {
          message.info(`插件 ${task.name} 下载已取消`);
        }
      }
      for (const [key, task] of Object.entries(before)) {
        if (task.repo === repo && !seen.has(key) && !startingDownloads.has(key) &&
            task === downloadProgress.value[key]) delete downloadProgress.value[key];
      }
    } catch (error: any) {
      if (storeVisible.value && repo === getCurrentStoreRepo()) {
        message.error('获取下载进度失败: ' + error.message);
      }
    } finally {
      pollingRepos.delete(repo);
      if (!pollingRepos.size && !hasActiveStoreDownloads()) stopStoreDownloadPolling();
    }
  };

  const pollStoreDownloads = () => {
    const repos = new Set(Object.values(downloadProgress.value).map((task) => task.repo));
    if (storeVisible.value) repos.add(getCurrentStoreRepo());
    repos.forEach((repo) => loadStoreDownloadStatus(repo));
  };

  const startStoreDownloadPolling = () => {
    if (pluginViewUnmounted) return;
    if (!storeDownloadRefreshInterval) {
      storeDownloadRefreshInterval = window.setInterval(pollStoreDownloads, 1000);
    }
    pollStoreDownloads();
  };

  const filteredStorePlugins = computed(() => {
    let list = storePlugins.value;
    if (storeInstallFilter.value === 'installed') {
      list = list.filter((p) => p.installed);
    } else if (storeInstallFilter.value === 'not-installed') {
      list = list.filter((p) => !p.installed);
    }
    if (storeSearchText.value) {
      const lower = storeSearchText.value.toLowerCase();
      list = list.filter((p) => p.name.toLowerCase().includes(lower));
    }
    return [...list].sort((a, b) => a.name.localeCompare(b.name));
  });

  const downloadFromStore = async (plugin: StorePlugin) => {
    if (incompatibleProxy.value || isStoreDownloadActive(plugin)) return;

    const repo = getCurrentStoreRepo();
    const key = getDownloadProgressKey(plugin.name, repo);
    startingDownloads.add(key);
    downloadProgress.value = {
      ...downloadProgress.value,
      [key]: {
        name: plugin.name,
        repo,
        status: 'pending',
        downloaded: 0,
        total: plugin.size,
        message: '等待下载',
      },
    };

    try {
      const progress = (await api.downloadStorePlugin(
        plugin.name,
        getCurrentStoreProxy(),
        repo
      )) as StorePluginDownloadProgress;
      startingDownloads.delete(key);
      downloadProgress.value = {
        ...downloadProgress.value,
        [getDownloadProgressKey(progress.name, progress.repo)]: progress,
      };
      startStoreDownloadPolling();
    } catch (error: any) {
      startingDownloads.delete(key);
      const nextProgress = { ...downloadProgress.value };
      delete nextProgress[key];
      downloadProgress.value = nextProgress;
      message.error(`下载失败: ` + error.message);
      if (!hasActiveStoreDownloads()) {
        stopStoreDownloadPolling();
      }
    }
  };

  const cancelStoreDownload = async (plugin: StorePlugin) => {
    const progress = getPluginDownloadProgress(plugin);
    const repo = progress?.repo || getCurrentStoreRepo();
    if (startingDownloads.has(getDownloadProgressKey(plugin.name, repo))) return;
    try {
      await api.cancelStorePluginDownload(plugin.name, repo);
      startStoreDownloadPolling();
    } catch (error: any) {
      message.error('取消下载失败: ' + error.message);
    }
  };

  watch(activeTab, () => {
    selectedRowKeys.value = [];
  });

  watch(storeVisible, (val) => {
    if (val) {
      fetchStorePlugins();
      startStoreDownloadPolling();
    } else if (!hasActiveStoreDownloads()) {
      stopStoreDownloadPolling();
    }
  });

  const handleBatchEnable = async () => {
    if (selectedRowKeys.value.length === 0) return;

    const hide = message.loading('正在批量启用插件...', 0);
    try {
      await api.enablePlugins(selectedRowKeys.value);
      message.success(`成功启用 ${selectedRowKeys.value.length} 个插件${plugins.value.some(p => p.type === 'nut' && selectedRowKeys.value.includes(p.name)) ? '，NUT 脚本变更请重启游戏服务器' : ''}`);
      selectedRowKeys.value = [];
      fetchPlugins();
    } catch (error: any) {
      message.error('批量启用失败: ' + error.message);
      fetchPlugins();
    } finally {
      hide();
    }
  };

  const handleBatchDisable = async () => {
    if (selectedRowKeys.value.length === 0) return;

    const hide = message.loading('正在批量禁用插件...', 0);
    try {
      await api.disablePlugins(selectedRowKeys.value);
      message.success(`成功禁用 ${selectedRowKeys.value.length} 个插件${plugins.value.some(p => p.type === 'nut' && selectedRowKeys.value.includes(p.name)) ? '，NUT 脚本变更请重启游戏服务器' : ''}`);
      selectedRowKeys.value = [];
      fetchPlugins();
    } catch (error: any) {
      message.error('批量禁用失败: ' + error.message);
      fetchPlugins();
    } finally {
      hide();
    }
  };

  const rowSelection = computed(() => {
    return {
      selectedRowKeys: selectedRowKeys.value,
      onChange: onSelectChange,
    };
  });

  const handleBatchDelete = async () => {
    if (selectedRowKeys.value.length === 0) return;

    const hide = message.loading('正在批量删除插件...', 0);
    try {
      // Execute deletions sequentially to avoid potential conflicts or backend overload
      // Or concurrent if backend supports it. Here sequential for safety.
      for (const name of selectedRowKeys.value) {
        await api.deletePlugin(name);
      }
      message.success(`成功删除 ${selectedRowKeys.value.length} 个插件`);
      selectedRowKeys.value = [];
      fetchPlugins();
    } catch (error: any) {
      message.error('批量删除部分失败: ' + error.message);
      // Refresh to see what was actually deleted
      fetchPlugins();
    } finally {
      hide();
    }
  };

  const onSelectChange = (keys: any[]) => {
    selectedRowKeys.value = keys;
  };

  const typeLabel = (type: string) => ({ nut: 'NUT', sm: 'SM', mix: 'MIX', other: '其他', unknown: '待识别' }[type] || '待识别');
  const typeColor = (type: string) => ({ nut: 'purple', sm: 'blue', mix: 'orange' }[type]);

  const openConfig = (plugin: Plugin) => {
    if (!canConfigure(plugin)) return;
    currentConfigPlugin.value = plugin.name;
    configModalVisible.value = true;
  };

  const openDetail = (pluginName: string, isStore: boolean = false) => {
    currentDetailPlugin.value = pluginName;
    currentDetailIsStore.value = isStore;
    detailModalVisible.value = true;
  };

  const localPluginRow = (record: Plugin) => ({
    onDblclick: () => openDetail(record.name),
  });

  const storePluginRow = (record: StorePlugin) => ({
    onDblclick: () => openDetail(record.name, true),
  });

  const enabledColumns = computed(() => {
    const cols = [
      {
        title: '插件名称',
        dataIndex: 'name',
        key: 'name',
        sorter: (a: Plugin, b: Plugin) => a.name.localeCompare(b.name),
      },
      {
        title: '类型',
        key: 'type',
        width: 84,
      },
      {
        title: '来源',
        key: 'source',
        width: 80,
      },
      {
        title: '操作',
        key: 'actions',
        width: 280,
        // 窄屏下表格需要横向滚动，固定操作列会挤掉插件名，仅在桌面端固定
        ...(isMobile.value ? {} : { fixed: 'right' as const }),
      },
    ];
    return isMobile.value ? cols.filter((c) => c.key !== 'source' && c.key !== 'type') : cols;
  });

  const disabledColumns = computed(() => {
    const cols = [
      {
        title: '插件名称',
        dataIndex: 'name',
        key: 'name',
        sorter: (a: Plugin, b: Plugin) => a.name.localeCompare(b.name),
      },
      {
        title: '类型',
        key: 'type',
        width: 84,
      },
      {
        title: '来源',
        key: 'source',
        width: 80,
      },
      {
        title: '操作',
        key: 'actions',
        width: 280,
        ...(isMobile.value ? {} : { fixed: 'right' as const }),
      },
    ];
    return isMobile.value ? cols.filter((c) => c.key !== 'source' && c.key !== 'type') : cols;
  });

  const storeColumns = computed(() => {
    const cols = [
      {
        title: '插件名称',
        dataIndex: 'name',
        key: 'name',
        ellipsis: true,
      },
      {
        title: '大小',
        dataIndex: 'size',
        key: 'size',
        width: 100,
      },
      {
        title: '操作',
        key: 'actions',
        width: 'clamp(176px, 35vw, 250px)',
      },
    ];
    return isMobile.value ? cols.filter((c) => c.key !== 'size') : cols;
  });

  // 桌面端使用固定表格布局，超长插件名在列内截断，避免把操作列挤出可视区
  const pluginListScroll = computed(() =>
    isMobile.value ? { x: 'max-content' as const } : { x: 720 },
  );

  const formatSize = (bytes: number) => {
    if (bytes === 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
  };

  const enabledPagination = reactive<TablePaginationConfig>({
    current: 1,
    pageSize: 10,
    showSizeChanger: true,
    pageSizeOptions: ['10', '20', '50', '100'],
    showTotal: (total: number) => `共 ${total} 条`,
  });

  const disabledPagination = reactive<TablePaginationConfig>({
    current: 1,
    pageSize: 10,
    showSizeChanger: true,
    pageSizeOptions: ['10', '20', '50', '100'],
    showTotal: (total: number) => `共 ${total} 条`,
  });

  const handleEnabledTableChange = (pag: TablePaginationConfig) => {
    enabledPagination.current = pag.current;
    enabledPagination.pageSize = pag.pageSize;
  };

  const handleDisabledTableChange = (pag: TablePaginationConfig) => {
    disabledPagination.current = pag.current;
    disabledPagination.pageSize = pag.pageSize;
  };

  const storePagination = reactive<TablePaginationConfig>({
    current: 1,
    pageSize: 20,
    showSizeChanger: true,
    pageSizeOptions: ['10', '20', '50', '100'],
    showTotal: (total: number) => `共 ${total} 个插件`,
  });

  const handleStoreTableChange = (pag: TablePaginationConfig) => {
    storePagination.current = pag.current;
    storePagination.pageSize = pag.pageSize;
  };
</script>

<template>
  <div class="space-y-6">
    <div class="flex flex-col md:flex-row justify-between items-start md:items-center gap-4">
      <div>
        <h1 class="text-2xl font-bold text-gray-800 dark:text-gray-100">插件管理</h1>
        <p class="text-gray-500 dark:text-gray-400 mt-1">管理服务器插件和模组</p>
      </div>
      <div class="flex flex-wrap justify-end gap-2">
        <a-button
          v-if="authStore.isAdmin"
          type="primary"
          ghost
          @click="openPresetModal"
          class="!flex !items-center !justify-center"
        >
          <template #icon><SettingOutlined /></template>
          应用预设
        </a-button>
        <a-popconfirm
          v-if="authStore.isAdmin"
          overlayClassName="plugin-export-popconfirm"
          placement="bottomRight"
          ok-text="确定"
          cancel-text="取消"
          @confirm="handleExportAllPlugins"
        >
          <template #title>
            <div class="max-w-[320px] leading-relaxed whitespace-normal">
              导出会在压缩时占用服务器 CPU，下载时占用服务器带宽，请勿在游戏时进行此操作。确定继续吗？
            </div>
          </template>
          <a-button
            :loading="exportingPlugins"
            :disabled="exportingPlugins"
            class="!flex !items-center !justify-center"
          >
            <template #icon><DownloadOutlined /></template>
            导出所有插件
          </a-button>
        </a-popconfirm>
        <a-button
          type="default"
          @click="fetchPlugins"
          :loading="loading"
          class="!flex !items-center !justify-center"
        >
          <template #icon><SyncOutlined /></template>
          刷新列表
        </a-button>
      </div>
    </div>

    <a-card :bordered="false" class="shadow-sm dark:bg-gray-800">
      <a-tabs v-model:activeKey="activeTab">
        <!-- Enabled Plugins Tab -->
        <a-tab-pane key="enabled" tab="已启用插件">
          <div
            class="mb-4 flex flex-col lg:flex-row justify-between items-start lg:items-center gap-4"
          >
            <div class="flex flex-col sm:flex-row gap-2 w-full lg:w-auto">
              <a-input
                v-model:value="searchText"
                placeholder="搜索插件..."
                class="w-full sm:w-[200px]"
                allow-clear
                @pressEnter="handleSearch"
              />
              <a-select
                v-model:value="sourceFilter"
                mode="multiple"
                :options="sourceOptions"
                placeholder="来源筛选"
                allow-clear
                class="w-full sm:w-[200px]"
                :max-tag-count="'responsive'"
              />
              <div class="flex gap-2 w-full sm:w-auto">
                <a-button
                  type="primary"
                  @click="handleSearch"
                  class="!flex !items-center !justify-center flex-1 sm:flex-none"
                >
                  <template #icon><SearchOutlined /></template>
                  搜索
                </a-button>
                <a-button
                  @click="handleReset"
                  class="!flex !items-center !justify-center flex-1 sm:flex-none"
                >
                  <template #icon><ReloadOutlined /></template>
                  重置
                </a-button>
              </div>
            </div>

            <div v-if="selectedRowKeys.length > 0 && authStore.isAdmin" class="flex gap-2">
              <div>
                <a-popconfirm
                  title="确定要禁用选中的插件吗？"
                  ok-text="确定"
                  cancel-text="取消"
                  @confirm="handleBatchDisable"
                >
                  <a-button danger>批量禁用 ({{ selectedRowKeys.length }})</a-button>
                </a-popconfirm>
              </div>
            </div>
          </div>

          <a-table
            :columns="enabledColumns"
            :data-source="filteredEnabledPlugins"
            :loading="loading"
            :pagination="enabledPagination"
            @change="handleEnabledTableChange"
            row-key="name"
            :scroll="pluginListScroll"
            :row-selection="rowSelection"
            :customRow="localPluginRow"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'name'">
                <div class="font-medium text-gray-700 dark:text-gray-200">
                  <a-tag v-if="isMobile" :color="sourceColor(record.source)" class="!mr-1">{{
                    sourceLabel(record.source)
                  }}</a-tag
                  >
                  <a-tag v-if="isMobile" :color="typeColor(record.type)" class="!mr-1" :title="record.type_error">{{ typeLabel(record.type) }}</a-tag>
                  <a-tooltip
                    v-if="!isMobile"
                    :title="record.name"
                    placement="topLeft"
                    :getPopupContainer="getBody"
                  >
                    <span class="block truncate">{{ record.name }}</span>
                  </a-tooltip>
                  <span v-else class="break-all">{{ record.name }}</span>
                </div>
                <div v-if="record.description" class="text-xs text-gray-400 dark:text-gray-500">
                  {{ record.description }}
                </div>
              </template>

              <template v-else-if="column.key === 'type'">
                <a-tag :color="typeColor(record.type)" :title="record.type_error">{{ typeLabel(record.type) }}</a-tag>
              </template>

              <template v-else-if="column.key === 'source'">
                <a-tag :color="sourceColor(record.source)" class="!cursor-default">
                  {{ sourceLabel(record.source) }}
                </a-tag>
              </template>

              <template v-else-if="column.key === 'actions'">
                <div class="flex gap-2">
                  <div v-if="authStore.isAdmin" class="inline-flex w-[104px]">
                    <a-popconfirm
                      title="确定要禁用这个插件吗？"
                      ok-text="确定"
                      cancel-text="取消"
                      :get-popup-container="getBody"
                      @confirm="togglePlugin(record as Plugin)"
                    >
                      <a-button
                        type="default"
                        danger
                        size="small"
                        class="!flex !items-center !justify-center"
                        :class="
                          (record as Plugin).has_smx
                            ? '!w-[72px] !rounded-r-none'
                            : '!w-[104px]'
                        "
                      >
                        <template #icon><PoweroffOutlined /></template>
                        禁用
                      </a-button>
                    </a-popconfirm>
                    <a-dropdown
                      v-if="(record as Plugin).has_smx"
                      :trigger="['click']"
                      placement="bottomRight"
                      :getPopupContainer="getBody"
                      :overlayStyle="{ width: '172px' }"
                    >
                      <a-button
                        type="default"
                        danger
                        size="small"
                        class="!flex !w-[32px] !items-center !justify-center !rounded-l-none !border-l-0 !px-0"
                      >
                        <template #icon><DownOutlined /></template>
                      </a-button>
                      <template #overlay>
                        <a-menu>
                          <a-menu-item key="unload" @click="hotTogglePlugin(record as Plugin)">
                            禁用并立即卸载 smx
                          </a-menu-item>
                          <a-menu-item key="load" @click="loadPluginImmediately(record as Plugin)">
                            立即加载 smx
                          </a-menu-item>
                          <a-menu-item
                            key="reload"
                            @click="reloadPluginImmediately(record as Plugin)"
                          >
                            立即重载 smx
                          </a-menu-item>
                        </a-menu>
                      </template>
                    </a-dropdown>
                  </div>
                  <a-tooltip
                    v-if="showConfigButton"
                    :title="canConfigure(record as Plugin) ? '' : '暂无可配置项'"
                    :getPopupContainer="getBody"
                  >
                    <span class="inline-flex">
                      <a-button
                        type="default"
                        size="small"
                        class="!flex !items-center !justify-center"
                        :disabled="!canConfigure(record as Plugin)"
                        @click="openConfig(record as Plugin)"
                      >
                        <template #icon><SettingOutlined /></template>
                        配置
                      </a-button>
                    </span>
                  </a-tooltip>
                  <a-button
                    type="default"
                    size="small"
                    class="!flex !items-center !justify-center"
                    @click="openDetail((record as Plugin).name)"
                  >
                    <template #icon><FileTextOutlined /></template>
                    详情
                  </a-button>
                </div>
              </template>
            </template>
          </a-table>
        </a-tab-pane>

        <!-- Disabled Plugins Tab -->
        <a-tab-pane key="disabled" tab="未启用插件" v-if="authStore.isAdmin">
          <div
            class="mb-4 flex flex-col lg:flex-row lg:flex-wrap justify-between items-start lg:items-center gap-4"
          >
            <div class="flex flex-col sm:flex-row gap-2 w-full lg:w-auto">
              <a-input
                v-model:value="searchText"
                placeholder="搜索插件..."
                class="w-full sm:w-[200px]"
                allow-clear
                @pressEnter="handleSearch"
              />
              <a-select
                v-model:value="sourceFilter"
                mode="multiple"
                :options="sourceOptions"
                placeholder="来源筛选"
                allow-clear
                class="w-full sm:w-[200px]"
                :max-tag-count="'responsive'"
              />
              <div class="flex gap-2 w-full sm:w-auto">
                <a-button
                  type="primary"
                  @click="handleSearch"
                  class="!flex !items-center !justify-center flex-1 sm:flex-none"
                >
                  <template #icon><SearchOutlined /></template>
                  搜索
                </a-button>
                <a-button
                  @click="handleReset"
                  class="!flex !items-center !justify-center flex-1 sm:flex-none"
                >
                  <template #icon><ReloadOutlined /></template>
                  重置
                </a-button>
              </div>
            </div>

            <div class="flex flex-wrap gap-2 w-full lg:w-auto lg:items-center">
              <div
                v-if="selectedRowKeys.length > 0 && authStore.isAdmin"
                class="flex gap-2 w-full sm:w-auto"
              >
                <div>
                  <a-popconfirm
                    title="确定要启用选中的插件吗？"
                    ok-text="确定"
                    cancel-text="取消"
                    @confirm="handleBatchEnable"
                  >
                    <a-button type="primary">批量启用 ({{ selectedRowKeys.length }})</a-button>
                  </a-popconfirm>
                </div>
                <div>
                  <a-popconfirm
                    title="确定要删除选中的插件吗？"
                    ok-text="确定"
                    cancel-text="取消"
                    @confirm="handleBatchDelete"
                  >
                    <a-button danger>批量删除 ({{ selectedRowKeys.length }})</a-button>
                  </a-popconfirm>
                </div>
              </div>

              <div class="flex flex-col sm:flex-row gap-2 w-full lg:w-auto">
                <a-upload
                  v-if="authStore.isAdmin"
                  :before-upload="handleUpload"
                  :accept="pluginArchiveExtensions.join(',')"
                  @reject="reportUnsupportedArchive"
                  :show-upload-list="false"
                  :disabled="uploading"
                  multiple
                  class="flex-1"
                >
                  <a-button
                    :loading="uploading"
                    title="支持 ZIP、7z、RAR4 和 RAR5，每次上传合计最多 512 MiB"
                    class="!flex !items-center !justify-center w-full"
                  >
                    <template #icon><UploadOutlined /></template>
                    上传插件 (ZIP/7z/RAR)
                  </a-button>
                </a-upload>

                <a-button
                  v-if="authStore.isAdmin"
                  type="primary"
                  @click="openStore"
                  class="flex-1 !flex !items-center !justify-center bg-green-600 hover:bg-green-500 border-green-600 hover:border-green-500"
                >
                  <template #icon><AppstoreAddOutlined /></template>
                  插件商店
                </a-button>
              </div>
            </div>
          </div>

          <a-table
            :columns="disabledColumns"
            :data-source="filteredDisabledPlugins"
            :loading="loading"
            :pagination="disabledPagination"
            @change="handleDisabledTableChange"
            row-key="name"
            :scroll="pluginListScroll"
            :row-selection="rowSelection"
            :customRow="localPluginRow"
          >
            <template #bodyCell="{ column, record }">
              <template v-if="column.key === 'name'">
                <div class="font-medium text-gray-700 dark:text-gray-200">
                  <a-tag v-if="isMobile" :color="sourceColor(record.source)" class="!mr-1">{{
                    sourceLabel(record.source)
                  }}</a-tag
                  >
                  <a-tag v-if="isMobile" :color="typeColor(record.type)" class="!mr-1" :title="record.type_error">{{ typeLabel(record.type) }}</a-tag>
                  <a-tooltip
                    v-if="!isMobile"
                    :title="record.name"
                    placement="topLeft"
                    :getPopupContainer="getBody"
                  >
                    <span class="block truncate">{{ record.name }}</span>
                  </a-tooltip>
                  <span v-else class="break-all">{{ record.name }}</span>
                </div>
                <div v-if="record.description" class="text-xs text-gray-400 dark:text-gray-500">
                  {{ record.description }}
                </div>
              </template>

              <template v-else-if="column.key === 'type'">
                <a-tag :color="typeColor(record.type)" :title="record.type_error">{{ typeLabel(record.type) }}</a-tag>
              </template>

              <template v-else-if="column.key === 'source'">
                <a-tag :color="sourceColor(record.source)" class="!cursor-default">
                  {{ sourceLabel(record.source) }}
                </a-tag>
              </template>

              <template v-else-if="column.key === 'actions'">
                <div class="flex items-center gap-2">
                  <div class="inline-flex w-[104px]">
                    <a-popconfirm
                      title="确定要启用这个插件吗？"
                      ok-text="确定"
                      cancel-text="取消"
                      :get-popup-container="getBody"
                      @confirm="togglePlugin(record as Plugin)"
                      :disabled="!authStore.isAdmin"
                    >
                      <a-button
                        type="primary"
                        size="small"
                        class="!flex !items-center !justify-center"
                        :class="
                          (record as Plugin).has_smx
                            ? '!w-[72px] !rounded-r-none'
                            : '!w-[104px]'
                        "
                        :disabled="!authStore.isAdmin"
                      >
                        <template #icon><PoweroffOutlined /></template>
                        启用
                      </a-button>
                    </a-popconfirm>
                    <a-dropdown
                      v-if="(record as Plugin).has_smx"
                      :trigger="['click']"
                      placement="bottomRight"
                      :getPopupContainer="getBody"
                      :overlayStyle="{ width: '172px' }"
                    >
                      <a-button
                        type="primary"
                        size="small"
                        class="!flex !w-[32px] !items-center !justify-center !rounded-l-none !border-l !px-0"
                        style="border-left-color: rgba(255, 255, 255, 0.45)"
                        :disabled="!authStore.isAdmin"
                      >
                        <template #icon><DownOutlined /></template>
                      </a-button>
                      <template #overlay>
                        <a-menu>
                          <a-menu-item key="load" @click="hotTogglePlugin(record as Plugin)">
                            启用并立即加载 smx
                          </a-menu-item>
                          <a-menu-item
                            key="unload"
                            @click="unloadPluginImmediately(record as Plugin)"
                          >
                            立即卸载 smx
                          </a-menu-item>
                        </a-menu>
                      </template>
                    </a-dropdown>
                  </div>

                  <a-button
                    type="default"
                    size="small"
                    class="!flex !items-center !justify-center"
                    @click="openDetail((record as Plugin).name)"
                  >
                    <template #icon><FileTextOutlined /></template>
                    详情
                  </a-button>

                  <a-popconfirm
                    v-if="authStore.isAdmin"
                    title="确定要删除这个插件吗？"
                    ok-text="确定"
                    cancel-text="取消"
                    :get-popup-container="getBody"
                    @confirm="deletePlugin(record as Plugin)"
                  >
                    <a-button
                      type="text"
                      danger
                      size="small"
                      class="!flex !items-center !justify-center"
                    >
                      <template #icon><DeleteOutlined /></template>
                      删除
                    </a-button>
                  </a-popconfirm>
                </div>
              </template>
            </template>
          </a-table>
        </a-tab-pane>
      </a-tabs>
    </a-card>

    <a-modal
      v-model:open="presetModalVisible"
      title="选择插件预设"
      :confirm-loading="applyingPreset"
      ok-text="应用"
      cancel-text="取消"
      :width="600"
    >
      <template #footer>
        <div class="flex justify-end gap-2" ref="footerContainerRef">
          <a-button @click="presetModalVisible = false">取消</a-button>
          <a-popconfirm
            title="此操作将重置所有插件状态，确定要继续吗？"
            ok-text="确定"
            cancel-text="取消"
            @confirm="confirmApplyPreset"
            :getPopupContainer="getPopupContainer"
          >
            <a-button type="primary" :loading="applyingPreset">应用</a-button>
          </a-popconfirm>
        </div>
      </template>
      <a-alert
        message="注意"
        description="应用预设将重置所有插件状态，禁用当前所有插件并按预设启用。配置项也会被覆盖。"
        type="warning"
        show-icon
        class="mb-6"
      />
      <div v-if="presets.length === 0" class="text-center py-4 text-gray-500">暂无可用预设</div>
      <div class="flex flex-col gap-2 max-h-[60vh] overflow-y-auto mt-6">
        <a-radio-group v-model:value="selectedPreset" button-style="solid" class="w-full">
          <div class="flex flex-col gap-3">
            <a-radio-button
              v-for="preset in presets"
              :key="preset.name"
              :value="preset.name"
              class="!h-auto !py-3 !px-4 !flex !items-center !rounded-md !border !border-gray-200 dark:!border-gray-700 hover:!border-blue-500 transition-all"
            >
              <div class="flex flex-col text-left w-full">
                <span class="font-medium text-base">{{ preset.name }}</span>
                <span
                  v-if="preset.desc"
                  class="text-sm mt-1 mb-0.5 whitespace-normal opacity-90"
                  :class="
                    selectedPreset === preset.name
                      ? 'text-white'
                      : 'text-gray-500 dark:text-gray-400'
                  "
                >
                  {{ preset.desc }}
                </span>
                <span
                  class="text-xs mt-0.5 opacity-75"
                  :class="
                    selectedPreset === preset.name
                      ? 'text-white'
                      : 'text-gray-400 dark:text-gray-500'
                  "
                >
                  包含 {{ preset.plugin_count || 0 }} 个插件
                </span>
              </div>
            </a-radio-button>
          </div>
        </a-radio-group>
      </div>
    </a-modal>

    <a-modal
      v-model:open="exportProgressVisible"
      title="导出所有插件"
      :width="460"
      :getContainer="getModalContainer"
      @cancel="handleExportModalCancel"
    >
      <div class="space-y-4">
        <a-alert
          message="导出会在压缩时占用服务器 CPU，下载时占用服务器带宽，请勿在游戏时进行此操作。"
          type="warning"
          show-icon
        />
        <a-alert
          v-if="exportDownloadError || exportProgress?.status === 'failed'"
          :message="exportDownloadError || exportProgress?.message || '导出失败'"
          type="error"
          show-icon
        />
        <a-alert
          v-else-if="exportDownloadCancelled || exportProgress?.status === 'cancelled'"
          :message="exportDownloadCancelled ? '下载已取消' : '导出已取消'"
          type="info"
          show-icon
        />
        <div>
          <div class="mb-2 font-medium">压缩插件</div>
          <a-progress
            :percent="exportPercent"
            :status="exportProgressStatus"
            :stroke-width="10"
          />
          <div class="text-sm text-gray-500 dark:text-gray-400">
            {{ exportProgressText }}
          </div>
        </div>
        <div v-if="exportDownloadProgress">
          <div class="mb-2 flex items-center gap-2 font-medium">
            <SyncOutlined v-if="downloadingPlugins" spin />
            下载插件
          </div>
          <a-progress
            :percent="exportDownloadProgress.percent ?? 0"
            :show-info="exportDownloadProgress.percent !== null"
            :status="exportDownloadStatus"
            :stroke-width="10"
          />
          <div class="text-sm text-gray-500 dark:text-gray-400" role="status">
            {{ exportDownloadText }}
          </div>
        </div>
      </div>
      <template #footer>
        <div class="flex justify-end gap-2">
          <a-button
            v-if="isPluginExportActive || downloadingPlugins"
            danger
            :loading="cancellingPluginExport"
            @click="cancelPluginExport(false)"
          >
            {{ downloadingPlugins ? '取消下载' : '取消导出' }}
          </a-button>
          <a-button v-else @click="exportProgressVisible = false">关闭</a-button>
        </div>
      </template>
    </a-modal>

    <a-drawer
      v-model:open="storeVisible"
      placement="right"
      width="min(800px, 100vw)"
      :bodyStyle="{ overflow: 'hidden', display: 'flex', flexDirection: 'column', padding: '24px' }"
    >
      <template #title>插件商店</template>
      <div class="flex flex-col flex-1 min-h-0">
        <div class="mb-4 space-y-4 flex-shrink-0">
          <div class="flex flex-col sm:flex-row sm:items-center gap-2">
            <span class="whitespace-nowrap font-medium text-gray-700 dark:text-gray-300">自定义仓库:</span>
            <a-select
              v-model:value="customRepo"
              class="w-full sm:flex-1"
              :options="repoOptions"
              mode="tags"
              :max-tag-count="1"
              show-search
              allow-clear
              placeholder="默认使用官方仓库"
            />
          </div>

          <div class="flex flex-col sm:flex-row sm:items-center gap-2">
            <span class="whitespace-nowrap font-medium text-gray-700 dark:text-gray-300"
              >加速源:</span
            >
            <a-select
              v-model:value="selectedProxy"
              class="w-full sm:flex-1"
              :options="proxyOptions"
              mode="tags"
              :max-tag-count="1"
              show-search
              allow-clear
              :placeholder="isOfficialRepo ? '默认使用官方镜像 laoyutang.cn' : '默认使用 GitHub 直连'"
            />
          </div>
          <a-alert
            v-if="incompatibleProxy"
            type="warning"
            show-icon
            message="官方镜像仅支持官方仓库。请为自定义仓库选择 GitHub 直连或其他加速源。"
          />

          <div class="flex flex-col sm:flex-row gap-2">
            <a-input
              v-model:value="storeSearchText"
              placeholder="搜索商店插件..."
              allow-clear
              class="w-full sm:flex-1"
            >
              <template #prefix>
                <SearchOutlined class="text-gray-400" />
              </template>
            </a-input>
            <a-button
              @click="fetchStorePlugins(true)"
              :loading="storeLoading"
              :disabled="incompatibleProxy"
              class="w-full sm:w-auto !flex !items-center !justify-center"
            >
              <template #icon><SyncOutlined /></template>
              刷新
            </a-button>
          </div>

          <div class="flex items-center gap-2">
            <span class="text-sm text-gray-500 dark:text-gray-400 whitespace-nowrap"
              >安装状态:</span
            >
            <div class="flex gap-1">
              <a-button
                :type="storeInstallFilter === 'all' ? 'primary' : 'default'"
                size="small"
                @click="storeInstallFilter = 'all'"
                >全部</a-button
              >
              <a-button
                :type="storeInstallFilter === 'not-installed' ? 'primary' : 'default'"
                size="small"
                @click="storeInstallFilter = 'not-installed'"
                >未安装</a-button
              >
              <a-button
                :type="storeInstallFilter === 'installed' ? 'primary' : 'default'"
                size="small"
                @click="storeInstallFilter = 'installed'"
                >已安装</a-button
              >
            </div>
          </div>
        </div>

        <a-table
          class="plugin-store-table"
          table-layout="fixed"
          :columns="storeColumns"
          :data-source="filteredStorePlugins"
          :loading="storeLoading"
          row-key="name"
          :scroll="{ scrollToFirstRowOnChange: true }"
          :pagination="storePagination"
          @change="handleStoreTableChange"
          size="middle"
          :customRow="storePluginRow"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'name'">
              <a-tooltip placement="topLeft" :getPopupContainer="getBody">
                <template #title>
                  <div style="word-break: break-all; white-space: normal; max-width: 280px">
                    {{ record.name }}
                  </div>
                </template>
                <div class="truncate">{{ record.name }}</div>
              </a-tooltip>
            </template>

            <template v-else-if="column.key === 'size'">
              <span :title="record.size + ' B'">{{ formatSize(record.size) }}</span>
            </template>

            <template v-else-if="column.key === 'actions'">
              <div class="flex flex-wrap items-center gap-1">
                <a-button
                  type="default"
                  size="small"
                  class="!flex !items-center !justify-center"
                  @click="openDetail((record as StorePlugin).name, true)"
                >
                  <template #icon><FileTextOutlined /></template>
                  详情
                </a-button>
                <a-tag
                  v-if="(record as StorePlugin).installed"
                  color="success"
                  class="!flex !items-center !w-fit gap-1 !cursor-default"
                >
                  <template #icon><CheckCircleOutlined /></template>
                  已安装
                </a-tag>
                <a-popconfirm
                  v-else-if="isStoreDownloadActive(record as StorePlugin)"
                  title="确定要取消下载这个插件吗？"
                  ok-text="确定"
                  cancel-text="取消"
                  :getPopupContainer="getBody"
                  @confirm="cancelStoreDownload(record as StorePlugin)"
                >
                  <a-button
                    type="primary"
                    danger
                    size="small"
                    class="!flex !items-center !justify-center min-w-[64px]"
                  >
                    <template #icon><SyncOutlined /></template>
                    <span :title="getStoreDownloadBytes(record as StorePlugin)">
                      {{ getStoreDownloadLabel(record as StorePlugin) }}
                    </span>
                  </a-button>
                </a-popconfirm>
                <a-button
                  v-else
                  type="primary"
                  size="small"
                  @click="downloadFromStore(record as StorePlugin)"
                  class="!flex !items-center !justify-center"
                >
                  <template #icon><DownloadOutlined /></template>
                  下载
                </a-button>
              </div>
            </template>
          </template>
        </a-table>
      </div>
    </a-drawer>

    <PluginConfigModal
      v-if="configPlugin"
      v-model:open="configModalVisible"
      :plugin-name="configPlugin.name"
      :plugin-type="configPlugin.type"
      :config-access="configPlugin.config_access"
    />

    <PluginDetailModal
      v-model:open="detailModalVisible"
      :plugin-name="currentDetailPlugin"
      :is-store-plugin="currentDetailIsStore"
      :proxy-url="currentDetailIsStore ? getCurrentStoreProxy() : ''"
      :repo="currentDetailIsStore ? getCurrentStoreRepo() : ''"
    />
  </div>
</template>

<style scoped>
  /* 商店表头和表体共用同一张表，避免分表时滚动条占宽不一致。 */
  .plugin-store-table,
  .plugin-store-table :deep(.ant-spin-nested-loading),
  .plugin-store-table :deep(.ant-spin-container),
  .plugin-store-table :deep(.ant-table),
  .plugin-store-table :deep(.ant-table-container) {
    display: flex;
    flex-direction: column;
    min-height: 0;
  }

  .plugin-store-table :deep(.ant-table-content) {
    overflow-y: auto;
  }

  .plugin-store-table :deep(.ant-table-thead > tr > th) {
    position: sticky;
    top: 0;
    z-index: 1;
  }

  .plugin-store-table :deep(.ant-pagination) {
    flex-shrink: 0;
  }

  /* 修复 Popconfirm 按钮在 flex 容器中换行的问题 */
  :deep(.ant-popconfirm-buttons) {
    display: flex;
    justify-content: flex-end; /* 按钮靠右对齐 */
    flex-wrap: nowrap;
    gap: 8px;
    white-space: nowrap;
  }

  :deep(.ant-popconfirm-buttons button) {
    margin-left: 0 !important;
  }

  /* Make Ant Design Upload component expand to fill flex container */
  :deep(.ant-upload-wrapper),
  :deep(.ant-upload) {
    display: block;
    width: 100%;
  }
  :deep(.ant-popconfirm-message) {
    white-space: nowrap;
  }

  :deep(.plugin-export-popconfirm) {
    max-width: min(360px, calc(100vw - 32px));
  }

  :deep(.plugin-export-popconfirm .ant-popconfirm-message) {
    align-items: flex-start;
    white-space: normal;
  }

  :deep(.plugin-export-popconfirm .ant-popconfirm-title) {
    white-space: normal;
    word-break: break-word;
  }

  /* 修复 RadioButton 垂直排列时的边框问题 */
  :deep(.ant-radio-button-wrapper) {
    margin-right: 0 !important;
    border-left-width: 1px !important;
  }

  :deep(.ant-radio-button-wrapper:not(:first-child)::before) {
    display: none !important;
  }
</style>
