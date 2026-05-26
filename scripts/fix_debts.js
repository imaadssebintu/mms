const fs = require('fs');
const path = require('path');

const filePath = path.join(__dirname, '..', 'app', 'templates', 'debts.html');
let content = fs.readFileSync(filePath, 'utf8');

// Find the script section
const scriptStart = content.indexOf('<script>');
const scriptEnd = content.lastIndexOf('</script>');

if (scriptStart === -1 || scriptEnd === -1) {
    console.error('Could not find script tags');
    process.exit(1);
}

const D = '$'; // literal dollar sign

const newScript = `<script>
    let page = 1;
    let loading = false;
    let hasMore = true;
    let searchTerm = "";
    let isEditMode = false;
    let isDeleteMode = false;
    let currentDebtId = null;

    const tableBody = document.getElementById('debtsTableBody');
    const loadingIndicator = document.getElementById('loadingIndicator');
    const loadMoreTrigger = document.getElementById('loadMoreTrigger');
    const noDataMessage = document.getElementById('noDataMessage');
    const searchInput = document.getElementById('debtSearchInput');
    const modal = document.getElementById('debtModal');

    async function fetchDebts(reset) {
        reset = reset || false;
        if (loading || (!hasMore && !reset)) return;
        if (reset) { page = 1; hasMore = true; tableBody.innerHTML = ''; noDataMessage.classList.add('hidden'); }

        loading = true;
        if (page === 1) loadingIndicator.classList.remove('hidden');

        try {
            const response = await fetch('/api/debts?page=' + page + '&search=' + encodeURIComponent(searchTerm));
            if (!response.ok) throw new Error('Ledger Access Failed');
            const data = await response.json();

            if (page === 1 && data.total !== undefined) {
                document.getElementById('stat-debtor-count').textContent = data.total;
                const totalPending = data.debts ? data.debts.reduce(function(sum, d) { return sum + d.remaining_balance; }, 0) : 0;
                document.getElementById('stat-pending-amount').textContent = 'Ush ' + totalPending.toLocaleString();
                const overdueCount = data.debts ? data.debts.filter(function(d) { return new Date(d.payment_deadline) < new Date(); }).length : 0;
                document.getElementById('stat-overdue-count').textContent = overdueCount;
            }

            if (data.debts && data.debts.length > 0) {
                data.debts.forEach(function(debt) {
                    const row = document.createElement('tr');
                    row.className = "group hover:bg-slate-50/80 transition-all duration-200 border-b border-slate-50 last:border-0";

                    const deadline = new Date(debt.payment_deadline);
                    const now = new Date();
                    const diffDays = Math.ceil((deadline - now) / (1000 * 60 * 60 * 24));
                    const statusClass = diffDays < 0 ? "bg-rose-50 text-rose-600 border-rose-100" : diffDays <= 7 ? "bg-amber-50 text-amber-600 border-amber-100" : "bg-emerald-50 text-emerald-600 border-emerald-100";
                    const statusText = diffDays < 0 ? Math.abs(diffDays) + 'd overdue' : diffDays + 'd left';

                    row.innerHTML =
                        '<td class="px-5 py-3">' +
                            '<span class="text-[10px] font-black text-slate-900 tracking-tight uppercase">' + (debt.car_number_plate || 'N/A') + '</span>' +
                        '</td>' +
                        '<td class="px-5 py-3">' +
                            '<div class="flex flex-col">' +
                                '<span class="text-[10px] font-black text-slate-700 uppercase tracking-wide truncate w-64">' + (debt.client_name || 'N/A') + '</span>' +
                                '<a href="tel:' + (debt.client_phone || '') + '" class="text-[8px] font-bold text-indigo-500 hover:underline transition-colors">' + (debt.client_phone || 'N/A') + '</a>' +
                            '</div>' +
                        '</td>' +
                        '<td class="px-5 py-3">' +
                            '<span class="text-[10px] font-black text-rose-600 tracking-tight">Ush ' + debt.remaining_balance.toLocaleString() + '</span>' +
                        '</td>' +
                        '<td class="px-5 py-3">' +
                            '<div class="flex items-center gap-2">' +
                                '<span class="px-2 py-0.5 rounded text-[8px] font-black uppercase tracking-tight border ' + statusClass + '">' + statusText + '</span>' +
                                '<span class="text-[8px] font-black text-slate-300 uppercase tracking-widest">' + deadline.toLocaleDateString() + '</span>' +
                            '</div>' +
                        '</td>' +
                        '<td class="px-5 py-3 text-right">' +
                            '<div class="flex justify-end gap-2 transition-all duration-300">' +
                                '<button onclick="editDebt(\\'' + debt.id + '\\')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-indigo-600 hover:border-indigo-500 rounded-lg transition-all shadow-sm">' +
                                    '<i class="fas fa-edit text-[9px]"></i>' +
                                '</button>' +
                                '<button onclick="deleteDebt(\\'' + debt.id + '\\')" class="w-7 h-7 flex items-center justify-center bg-white border border-slate-200 text-slate-400 hover:text-rose-600 hover:border-rose-500 rounded-lg transition-all shadow-sm">' +
                                    '<i class="fas fa-trash text-[9px]"></i>' +
                                '</button>' +
                            '</div>' +
                        '</td>';
                    tableBody.appendChild(row);
                });
                page++;
                hasMore = data.has_more;
            } else if (page === 1) {
                noDataMessage.classList.remove('hidden');
                hasMore = false;
            } else {
                hasMore = false;
            }
        } catch (error) { console.error('Ledger Sync Critical Failure:', error); }
        finally { loading = false; loadingIndicator.classList.add('hidden'); }
    }

    function openDebtModal() {
        isEditMode = false; isDeleteMode = false; currentDebtId = null;
        document.getElementById('debtForm').reset();
        document.getElementById('debtIdField').value = '';
        document.getElementById('deleteConfirmArea').classList.add('hidden');
        document.getElementById('debtModalTitle').textContent = 'New Debt Record';
        document.getElementById('debtModalSubtitle').textContent = 'Register a new receivable';
        document.getElementById('debtSubmitText').textContent = 'Create Debt';
        document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-plus';
        var fields = document.querySelectorAll('#debtForm input, #debtForm select, #debtForm textarea');
        for (var i = 0; i < fields.length; i++) fields[i].disabled = false;
        document.getElementById('debtSubmitBtn').classList.remove('hidden');
        document.getElementById('debtSubmitBtn').style.display = '';
        modal.classList.remove('hidden');
        setTimeout(function() { modal.classList.add('opacity-100'); modal.children[0].classList.remove('scale-95'); modal.children[0].classList.add('scale-100'); }, 10);
    }

    function closeDebtModal() {
        modal.classList.remove('opacity-100');
        modal.children[0].classList.remove('scale-100');
        modal.children[0].classList.add('scale-95');
        setTimeout(function() { modal.classList.add('hidden'); }, 300);
    }

    async function editDebt(id) {
        try {
            var res = await fetch('/api/debts?search=&limit=50');
            if (!res.ok) throw new Error();
            var data = await res.json();
            var debt = null;
            for (var i = 0; i < data.debts.length; i++) {
                if (data.debts[i].id === id) { debt = data.debts[i]; break; }
            }
            if (!debt) throw new Error('Not found');

            isEditMode = true; isDeleteMode = false; currentDebtId = id;
            document.getElementById('debtIdField').value = debt.id;
            document.getElementById('debtClientIdField').value = debt.client_id || '';
            document.getElementById('debtCarIdField').value = debt.car_id || '';
            document.getElementById('debtClientDisplay').value = debt.client_name || '';
            document.getElementById('debtCarDisplay').value = debt.car_number_plate || '';
            document.getElementById('debtBalanceField').value = debt.remaining_balance || 0;
            document.getElementById('debtDeadlineField').value = new Date(debt.payment_deadline).toISOString().slice(0, 10);
            document.getElementById('debtNextPayField').value = new Date(debt.next_payment_date).toISOString().slice(0, 10);
            document.getElementById('debtStatusField').value = debt.status || 'pending';

            document.getElementById('deleteConfirmArea').classList.add('hidden');
            document.getElementById('debtModalTitle').textContent = 'Edit Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Modify receivable record';
            document.getElementById('debtSubmitText').textContent = 'Save Changes';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-check';
            for (var i = 0; i < fields.length; i++) fields[i].disabled = false;
            document.getElementById('debtSubmitBtn').classList.remove('hidden');
            document.getElementById('debtSubmitBtn').style.display = '';

            modal.classList.remove('hidden');
            setTimeout(function() { modal.classList.add('opacity-100'); modal.children[0].classList.remove('scale-95'); modal.children[0].classList.add('scale-100'); }, 10);
        } catch (err) { console.error(err); showToast('Failed to load debt data', 'error'); }
    }

    function deleteDebt(id) {
        currentDebtId = id; isDeleteMode = true;
        fetch('/api/debts?search=&limit=50').then(function(r) { return r.json(); }).then(function(data) {
            var debt = null;
            for (var i = 0; i < data.debts.length; i++) {
                if (data.debts[i].id === id) { debt = data.debts[i]; break; }
            }
            if (!debt) throw new Error('Not found');
            document.getElementById('debtIdField').value = debt.id;
            document.getElementById('debtClientIdField').value = debt.client_id || '';
            document.getElementById('debtCarIdField').value = debt.car_id || '';
            document.getElementById('debtClientDisplay').value = debt.client_name || '';
            document.getElementById('debtCarDisplay').value = debt.car_number_plate || '';
            document.getElementById('debtBalanceField').value = debt.remaining_balance || 0;
            document.getElementById('debtDeadlineField').value = new Date(debt.payment_deadline).toISOString().slice(0, 10);
            document.getElementById('debtNextPayField').value = new Date(debt.next_payment_date).toISOString().slice(0, 10);
            document.getElementById('debtStatusField').value = debt.status || 'pending';

            document.getElementById('debtModalTitle').textContent = 'Delete Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Warning - irreversible action';
            document.getElementById('debtSubmitText').textContent = 'Delete Debt';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-trash';
            document.getElementById('debtSubmitBtn').classList.add('hidden');
            document.getElementById('debtSubmitBtn').style.display = 'none';
            var fields = document.querySelectorAll('#debtForm input, #debtForm select, #debtForm textarea');
            for (var i = 0; i < fields.length; i++) fields[i].disabled = true;
            document.getElementById('deleteConfirmArea').classList.remove('hidden');

            modal.classList.remove('hidden');
            setTimeout(function() { modal.classList.add('opacity-100'); modal.children[0].classList.remove('scale-95'); modal.children[0].classList.add('scale-100'); }, 10);
        }).catch(function(err) { console.error(err); showToast('Failed to load debt data', 'error'); });
    }

    function cancelDelete() {
        isDeleteMode = false;
        if (isEditMode) {
            document.getElementById('deleteConfirmArea').classList.add('hidden');
            document.getElementById('debtSubmitBtn').classList.remove('hidden');
            document.getElementById('debtSubmitBtn').style.display = '';
            document.getElementById('debtModalTitle').textContent = 'Edit Debt';
            document.getElementById('debtModalSubtitle').textContent = 'Modify receivable record';
            document.getElementById('debtSubmitText').textContent = 'Save Changes';
            document.getElementById('debtSubmitBtn').querySelector('i').className = 'fas fa-check';
        } else { closeDebtModal(); }
    }

    async function confirmDelete() {
        if (!currentDebtId) return;
        try {
            var res = await fetch('/api/debts/' + currentDebtId, { method: 'DELETE' });
            if (!res.ok) throw new Error();
            closeDebtModal(); fetchDebts(true);
            showToast('Debt deleted successfully', 'success');
        } catch (err) { console.error(err); showToast('Failed to delete debt', 'error'); }
    }

    document.getElementById('debtForm').addEventListener('submit', async function(e) {
        e.preventDefault();
        if (isDeleteMode) return;
        var fd = new FormData(e.target);
        var data = Object.fromEntries(fd.entries());
        delete data.id;
        data.remaining_balance = parseFloat(data.remaining_balance) || 0;
        data.payment_deadline = new Date(data.payment_deadline).toISOString();
        data.next_payment_date = new Date(data.next_payment_date).toISOString();

        var btn = document.getElementById('debtSubmitBtn');
        var orig = btn.innerHTML;
        btn.disabled = true;
        btn.innerHTML = '<i class="fas fa-spinner fa-spin"></i> Processing...';
        try {
            var res;
            if (isEditMode && currentDebtId) {
                res = await fetch('/api/debts/' + currentDebtId, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
            } else {
                res = await fetch('/api/debts/', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
            }
            if (res.ok) { closeDebtModal(); fetchDebts(true); showToast(isEditMode ? 'Debt updated' : 'Debt created', 'success'); e.target.reset(); }
            else { var errData = await res.json(); showToast(errData.error || 'Failed', 'error'); btn.disabled = false; btn.innerHTML = orig; }
        } catch (err) { console.error(err); showToast('Failed', 'error'); btn.disabled = false; btn.innerHTML = orig; }
    });

    function showToast(msg, type) {
        var t = document.getElementById('toast');
        var ti = document.getElementById('toastInner');
        var ic = document.getElementById('toastIcon');
        var tm = document.getElementById('toastMessage');
        tm.textContent = msg;
        ti.className = 'px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0 ' + (type === 'success' ? 'bg-emerald-50 border-emerald-200 text-emerald-700' : 'bg-rose-50 border-rose-200 text-rose-700');
        ic.className = (type === 'success' ? 'fas fa-check-circle text-emerald-500' : 'fas fa-exclamation-circle text-rose-500') + ' text-sm';
        t.classList.remove('hidden');
        setTimeout(function() { ti.classList.remove('translate-x-full', 'opacity-0'); ti.classList.add('translate-x-0', 'opacity-100'); }, 10);
        setTimeout(function() { ti.classList.remove('translate-x-0', 'opacity-100'); ti.classList.add('translate-x-full', 'opacity-0'); setTimeout(function() { t.classList.add('hidden'); }, 300); }, 3500);
    }

    var debounceTimer;
    searchInput.addEventListener('input', function(e) { searchTerm = e.target.value; clearTimeout(debounceTimer); debounceTimer = setTimeout(function() { fetchDebts(true); }, 400); });

    var observer = new IntersectionObserver(function(entries) { if (entries[0].isIntersecting && hasMore && !loading) fetchDebts(); }, { threshold: 0.1 });
    observer.observe(loadMoreTrigger);

    fetchDebts();
</script>`;

content = content.substring(0, scriptStart) + newScript + content.substring(scriptEnd + 9); // 9 = length of '</script>'

// Add toast notification before </body> if not already there
if (content.indexOf('id="toast"') === -1) {
    const toastHtml = '\n<!-- Toast Notification -->\n<div id="toast" class="fixed top-6 right-6 z-[200] hidden">\n    <div class="px-5 py-3 rounded-xl shadow-2xl border flex items-center gap-3 min-w-[280px] transform transition-all duration-300 translate-x-full opacity-0"\n        id="toastInner">\n        <i id="toastIcon" class="fas fa-check-circle text-sm"></i>\n        <span id="toastMessage" class="text-[11px] font-black uppercase tracking-widest"></span>\n    </div>\n</div>\n\n';
    const bodyEnd = content.indexOf('</body>');
    if (bodyEnd !== -1) {
        content = content.substring(0, bodyEnd) + toastHtml + content.substring(bodyEnd);
    }
}

fs.writeFileSync(filePath, content, 'utf8');
console.log('debts.html script section replaced successfully');
