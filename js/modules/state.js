export const state = {
    userRole: 'admin',
    currentView: 'dashboard',
    subnets: [],
    activeSubnetId: null,
    activeSubnet: null,
    activeIps: [],
    csrfToken: '',
    tagsData: [],
    lastSearch: {},
    // Site/location rows shared by the inventory tree and the subnet modal
    // (loaded together with the subnets in navigation.js).
    locations: [],
    // Topology module
    topologyTree: { locations: [], racks: [], devices: [] },
    activeRackId: null,
    activeRack: null,
    activeRackDevices: [],
    activeDeviceId: null
};

export const dom = {
    authSection: document.getElementById('auth-section'),
    mainSection: document.getElementById('main-section'),
    contentArea: document.getElementById('content-area'),
    searchInput: document.getElementById('search-input'),
    // Modals
    subnetModal: document.getElementById('subnet-modal'),
    ipModal: document.getElementById('ip-modal'),
    snmpModal: document.getElementById('snmp-modal'),
    passwordModal: document.getElementById('password-modal'),
    userModal: document.getElementById('user-modal'),
    tagModal: document.getElementById('tag-modal'),
    // Topology modals
    locationModal: document.getElementById('location-modal'),
    rackModal: document.getElementById('rack-modal'),
    deviceModal: document.getElementById('device-modal'),
    portModal: document.getElementById('port-modal'),
    linkModal: document.getElementById('link-modal'),
    discoverModal: document.getElementById('discover-modal')
};
