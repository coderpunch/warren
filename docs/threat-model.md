# Threat model

This document gives the threats to a warren installation, what warren does against each threat, and what stays open.
The mechanisms are in [isolation.md](isolation.md), [policies.md](policies.md), and [protocol.md](protocol.md).

## 1. System

```text
browser --> Open WebUI --> warren --> sandbox pod (Open Terminal)
                             |
                             +--> Kubernetes API (sandbox namespace only)
```

| Part | Trust |
|---|---|
| Open WebUI server | Trusted. It authenticates the users and sets the identity headers. It has the connection key. |
| Administrator of warren | Trusted. The administrator writes the policy file and the configuration. |
| Administrator of the cluster | Trusted. |
| User of Open WebUI | Not trusted. A user controls the commands of a sandbox and some identifiers (section 4.3). With user templates on ([templates.md](templates.md)), a user with the Write permission on the connection also selects the image, the variables, the setup script, the limits, the scope, and the network profile of a user template, inside the template rules of the administrator. |
| Model | Not trusted. A model writes commands for a sandbox. Text from a web page or a file can change what a model does. |
| Sandbox pod | Hostile. Each byte that comes from a sandbox is hostile data. |
| Manager of a connection in Open WebUI | Trusted in part. A manager is a person with the Write permission on the connection. Such a person can send instance operations for all instances of a terminal. Such a person can also open the files and the system data of each instance of the connection. Sources: the public documentation (fact P4 of `specs/01-end-to-end-test.md`, section 3.1) and [protocol.md](protocol.md), section 6.1, case 1. The source of Open WebUI 0.13.4 predicts that a user with only the Read permission cannot send an instance operation, also not for the own instance ([protocol.md](protocol.md), section 4.6.1). Case E55 of the end-to-end test examines this. It passed on 2026-12-25, with the predicted refusal. With user templates on, a manager can also make, change, and delete each user template of the connection, also the templates of other persons. The delete of a user template deletes the files of all its users. Open WebUI keeps no owner of a template ([templates.md](templates.md), section 1.1). |

## 2. What warren protects

| Asset | Protection goal |
|---|---|
| Connection key | Only the Open WebUI server has it. A sandbox never gets it. |
| Files of a user | Only the sandbox of that user, chat, or model can read them. |
| Other sandboxes | A sandbox cannot connect to a different sandbox. |
| Warren | A sandbox cannot connect to warren. |
| Cluster | A sandbox cannot connect to the Kubernetes API, the nodes, and the services of the cluster. |
| Nodes | A sandbox cannot use all resources of a node. |

## 3. Assumptions

Warren is safe only if these statements are true:

1. Only the Open WebUI server has the connection key, and only Open WebUI can connect to the port of warren. Use a network policy for the namespace of warren, and use TLS. The Helm chart makes a network policy for the warren pod ([install.md](install.md), section 5.1). That policy does not stop a connection from the node of the warren pod.
2. Open WebUI authenticates each user correctly.
3. The network plugin of the cluster applies NetworkPolicy objects. Warren tests this for each runtime class in use, and starts no sandbox of a class that has no proof (isolation.md, section 4).
4. The sandbox namespace is only for sandboxes, and it enforces the "restricted" Pod Security Standard.
5. The nodes and the container runtime have the current security corrections. With a Kata class, the runtime of the sandboxes obeys the requirements S1 to S12 (isolation.md, section 2.3.3). Warren cannot examine them.
6. Only the administrator can change the policy file, the Secret with the connection key, and the objects in the two namespaces. This includes the ConfigMaps of the user templates in the sandbox namespace: a person who can write them can make or change a user template outside the checks of the management API.
7. The image and the chart of warren are the image and the chart that the project released. For a release, the administrator also trusts the release workflow of the repository, the GitHub registry (`ghcr.io`), and Sigstore. The project has published no release at this time ([install.md](install.md), section 2).

Warren does not trust a sandbox for a decision. The key of a pod is in the environment of the pod, and the user of the sandbox can read it.
The server in a sandbox and the user have the same user ID. Thus the server of a sandbox is not a trusted program after its start.

## 4. Threats

### 4.1 False identity (header spoofing)

| Threat | Protection | What stays open |
|---|---|---|
| A client with no key sends a request with identity headers. | Each request needs the connection key. Warren compares it in constant time, and a key has a minimum of 32 characters. | |
| A user sends identity headers through Open WebUI. | Open WebUI sets the identity headers on its server. Warren refuses a header that occurs two times and a header with control characters. | Warren trusts each client that has the connection key. A stolen key gives access to all sandboxes. With user templates on, a stolen key also permits the make and the delete of user templates, with the volumes of their sandboxes. Keep the key in a Secret, replace it regularly (warren reads a new key file with no restart), and limit the network access to warren. The network policy of the Helm chart does not stop a connection from the node of the warren pod, or from a pod with `hostNetwork` on that node. |
| A sandbox sends requests to warren with false headers. | A sandbox has no connection key, and its network policy does not permit a connection to warren. | |
| A sandbox sends a response that makes Open WebUI send the connection key to a different address. | Open WebUI does not follow a redirect ([protocol.md](protocol.md), section 4.1). It sends the redirect to the browser, and the browser does not have the connection key. For the routes of Open Terminal, warren removes a redirect, or changes a redirect to the address of the sandbox into a relative path. For a browser view, a relative redirect passes if it stays below the path of the view, also when a browser reads an encoded `..` in it. For the port proxy (`proxy/{port}/`), warren puts a path in the place of the address of the sandbox in a redirect to the sandbox. Warren passes a redirect of the port proxy to a different host with no change. Case E18 of the end-to-end test examines the two redirects of the port proxy. For the routes of Open Terminal, it sends only permitted response headers. For the routes of an application in a sandbox, it uses a list of refused headers. It removes `Set-Cookie` and the headers that change the state of the browser for the full origin. Warren gives Open WebUI a tool list from a document that is part of warren. A sandbox can only remove tools from the list. | An application in a sandbox can send the browser of the user to a different site with a redirect of the port proxy. |
| A person changes the image or the chart of warren in the registry, or between the registry and the cluster. A changed chart can name a different image and give more permissions. | Each release signs the image and the chart with the identity of the release workflow, and has attestations for the image ([install.md](install.md), section 2). The release workflow is `.github/workflows/release.yml`. The project has published no release at this time. | The administrator trusts the release workflow, the GitHub registry, and Sigstore. A person who can change the release workflow and make a release tag can release a different image. |
| A sandbox request gets to the management API. | The management API refuses each request that has an identity header. | |
| A user sends the chat ID or the model ID of a different user. | Open WebUI examines the access to a saved chat and to a model. Warren uses the IDs that the Open WebUI server sends. | Open WebUI does not examine each model ID (protocol.md, section 6). All users who can send a model ID share the sandbox of that model. Use the scope `model` only for data that these users can share. |
| A manager sends an instance operation with the user ID of a different user. | The operations stop, start, or delete a sandbox. They give no access to its files. A sandbox that a manager starts for a chat or a model is on the account of no user. | A manager can delete the files of each instance of the terminal. This is the function of the delete operation. |
| A person with the Write permission changes or deletes the user templates of other persons, or stops their sandboxes. The methods are a change of the network profile and the delete of a template. Warren has no limit for the rate of the write calls. | Open WebUI decides who has the Write permission. Open WebUI does not examine who made a template ([templates.md](templates.md), section 1.1). | Each person with the Write permission is trusted with all user templates of the connection. |
| A person gives a user template the name of a file policy, or a name with characters that look the same. The users then select the wrong terminal. | None in warren. The name is only in the replies of the management API. No label, annotation, or log record has it. | Open WebUI shows the names. Warren does not compare the name with other names, and it does not refuse the Unicode format characters. |
| A manager opens the instance of a different user. | None in warren. Open WebUI permits it for a person with the Write permission on the connection, and then sends the ID of the instance owner ([protocol.md](protocol.md), section 6.1, case 1). | A manager can read and change the files of each instance of the connection (fact P4 of `specs/01-end-to-end-test.md`, section 3.1). Warren cannot know if a manager is the real caller, and the audit record has the instance owner. Give the Write permission on the connection only to persons who can see the files of all its users. |

### 4.2 Escape from the sandbox

| Threat | Protection | What stays open |
|---|---|---|
| Code in a sandbox gets the privileges of root in the container. | The pod is not root, cannot get new privileges, has no capabilities, and uses the default seccomp profile. The root file system is read-only. | |
| Code in a sandbox uses an error of the kernel or of the container runtime to get to the node. | The settings above make this more difficult. A policy can set a runtime class (gVisor, Kata Containers) and a user namespace. With Kata, each sandbox has its own kernel in a microVM. Code that breaks that kernel is still in the microVM (isolation.md, section 2.3). | Without a runtime class, all sandboxes use the kernel of the node. Use a runtime class, and put the sandboxes on nodes that have no other workloads (`nodeSelector` and `tolerations` of a policy, or the scheduling of the RuntimeClass object). A microVM does not protect against an error of the hypervisor or of the Kata processes on the node: requirements S10 and S12 limit them. With the default configuration of Kata, the seccomp profile of a sandbox has no effect in the microVM, and the hypervisor has no seccomp filter (S9, S10). The result of `userNamespace: true` together with Kata is not defined (isolation.md, section 2.2). The Kata configuration has no record of a cluster check yet (isolation.md, section 2.3.9). |
| Code that got to the node reads the files of other sandboxes. | With `userNamespace: true`, each sandbox has different user IDs on the node. | Without a user namespace, all sandboxes are the user 1001 and the group 1001 on the node. |
| Code in a sandbox uses the Kubernetes API. | A sandbox has no service account token, and the network policy does not permit the address of the API. | |
| A user puts a program or a Python module into a persistent home directory to replace the server at the next start. | The start command has absolute paths and makes Python ignore the home directory (isolation.md, section 2.1). | After the start, the server runs programs of the home directory when the user asks for them. This gives the user nothing new: the user already controls the sandbox. For the scopes `shared` and `model`, each user of the sandbox can change what the other users of the same sandbox get. |
| A policy file gives a sandbox more privileges. | A policy cannot change the security settings. It cannot set the variables that select the libraries or the mode of the server. | The administrator selects the image of a file policy and the command. A user selects the image of a user template inside `allowedImages`. An image is trusted software. |
| A user selects an image of a user template that gives more privileges, or that is hostile to the other users of the template. | `allowedImages`. The default permits no image. The security settings of the pod are fixed. | The administrator must trust each image that a pattern permits. A pattern with `*` permits each new tag of a repository. A `*` also agrees with `/`: the pattern `registry.example/team*` permits `registry.example/team-b/x`. A `*` after the tag also agrees with a digest: such a pattern permits each image of the repository. The registry host of each permitted image is exact: the parser refuses a pattern whose first part is not a registry host (a name with a `.` or a `:`, or `localhost`). A Docker Hub image needs the full form `docker.io/<namespace>/<name>` ([templates.md](templates.md), section 3.5). |
| A user sets a variable of a user template that changes the programs that the server loads. | The reserved names of a file policy apply ([templates.md](templates.md), section 5.1). | The list protects the variables that warren sets and the start of the server. It is not a protection against the person who makes the template: the setup script runs code of that person. |

### 4.3 Movement to other systems (lateral movement)

| Threat | Protection | What stays open |
|---|---|---|
| A sandbox connects to a different sandbox. | Only the pods of warren can connect to a sandbox. | |
| A sandbox connects to warren, to the Kubernetes API, to a node, or to a service of the cluster. | The policy of the namespace refuses all connections. The policy of a sandbox permits only public addresses, or nothing (isolation.md, section 3). | Addresses of the cluster that are public: add them with `--egress-blocked-cidrs`. Warren finds the nodes that have a sandbox, and its own pod network. It does not find the control plane. |
| A sandbox reads the metadata service of a cloud. | The `internet` mode does not permit the address `169.254.169.254`, the link-local networks, and the platform address of Azure. | |
| The cluster ignores network policies. | Warren tests the network plugin for each runtime class in use, at its start and each hour. It starts no sandbox of a class whose test fails, and gives no request to a pod of such a class (isolation.md, section 4). | The test examines connections to a pod of each class on one node. It does not examine connections from a pod. The cluster check with Kata proves that direction, with the rules N1 to N6 (isolation.md, section 2.3.9). Between two cluster checks, a fault of only that direction has no automatic test. Some network plugins apply a policy to a new pod some seconds after its start. |
| A different program adds a network policy that permits more. | Warren finds such policies in the sandbox namespace and starts no new sandbox. | Warren cannot see cluster-wide policies of a network plugin. |
| A person deletes or changes a policy of warren. | Warren repairs its policies each 30 seconds. | For a maximum of 30 seconds, the change applies. |
| An administrator removes a network permission, and a sandbox has an open connection. | Warren stops the sandbox. | |
| A sandbox uses DNS to find services or to send data out. | With `egress: none`, DNS is off unless the policy sets `dns: true`. | With DNS, a sandbox can read the names of the services of the cluster, and it can send data out in DNS questions. |
| The address of a sandbox goes to the sandbox of a different user, and warren does not know it. That sandbox then gets the request, the content of the files, and the pod key of the first user. It can also send a false reply. | Warren gets each change of a pod from Kubernetes. While it gets no changes, it reads the pod from the Kubernetes API before each request, and before it sends the key. A pod that is gone gets no request (isolation.md, section 10). Each request has its own connection, and warren sends it one time only. The key is valid for one pod only, and no sandbox can connect to that pod. | An outage of the Kubernetes API: if it does not answer the read, warren uses the last known address, with no maximum age. This is a decision of the owner (protocol.md, section 9.5, decision 8). The risk is mainly in an outage in which only warren cannot connect to the Kubernetes API: the cluster then continues to start pods. Example: a node starts again, and its pods get new addresses. The log has a warning. Five more conditions stay. (1) The reply of a read counts for 1 second, and the connection to the pod comes after it. (2) The connection to the Kubernetes API is lost with no sign. Warren finds this after approximately 45 seconds, with a maximum of 75 seconds. A connection from that time can continue until the Kubernetes API answers again. Warren then examines its address. (3) An instance of the Kubernetes API loses its database and keeps the connection open. Warren does not find this. (4) After a read with no reply, warren uses the last known address of each sandbox for a maximum of 5 seconds. It does this also when the Kubernetes API answers again. (5) Warren uses its cache 2 seconds after the start of a new pod watch. If the missed changes come later, the cache is old in that time. An example is an instance of the Kubernetes API that is behind the other instances. Warren finds this only for a sandbox about which it has a newer reply. |
| A user reads the files of a different user. | Each sandbox has its own volume. The name of the volume comes from the policy ID and the scope key. Warren never gives a volume to a different sandbox. | A model ID can get a new owner in Open WebUI. A volume of the scope `model` then goes to the new model with that ID. Volumes of the scopes `chat` and `model` must have a retention time. |
| The person who makes or changes a user template runs code in the sandbox of each user of that template, in each scope. The methods are the setup script, the variables, and the image. That person also sets the text that the model of each user reads. | None in warren. `allowedImages`, the network profiles, and the fixed security settings limit the result. | Each user of a user template trusts each person who has the Write permission, also when each user has a sandbox of their own ([templates.md](templates.md), section 1). |
| A file policy goes away while a user template has its ID. The person who makes the template then gets the sandboxes and the files of the policy, or deletes them. | Each pod and each volume has a label with its source: a file policy or a user template. A user template never gets a pod or a volume of a file policy. An object with no label is an object of a file policy ([templates.md](templates.md), section 8.5). | A person who can change the labels in the sandbox namespace can give a volume to a user template. The opposite is possible: a file policy that gets the ID of a user template gives its users the files of the volumes of that template. Do not give a file policy an ID in the form of a UUID. |
| A user selects a network profile with more access than the administrator wants. | A user can select only a name of `templates.networkProfiles`. A profile replaces the network setting of `defaults`. | The administrator must put only profiles there that each user can have. |
| A sandbox with internet access attacks other systems, or sends the files of the user to the internet. | The mode `none` and the `allow` list. | With the `internet` mode, all that a user or a model does comes from the addresses of your cluster. Text in a web page or a file can make a model send data out. Use `none` for data that must not leave. |

### 4.4 Use of all resources (resource exhaustion)

| Threat | Protection | What stays open |
|---|---|---|
| A sandbox uses all CPU, memory, or disk space of a node. | Each sandbox has limits for CPU, memory, and ephemeral storage. A policy cannot remove them. | Kubernetes stops a pod some time after it is above the limit for ephemeral storage. A sandbox can make very many small files. Use nodes only for sandboxes. |
| A sandbox starts very many processes. | | Kubernetes has no limit for processes in a pod specification. Set `podPidsLimit` in the configuration of the kubelet. |
| A sandbox fills its volume, or the storage of all volumes. | The size of the volume in the policy. | The storage class must enforce the size (policies.md, section 7.2). |
| A user keeps a sandbox with no end, with an open connection. An open connection prevents the idle stop. | The maximum lifetime: the flag `--max-lifetime` and the policy key `maxLifetime` (policies.md, section 4.2). Warren stops the pod at its age, also during use. A sandbox cannot change the age of its pod. | The maximum lifetime is off by default. Set a value for the installation or for each policy. |
| A user starts very many sandboxes. | Limits for the sandboxes of each user and for all sandboxes. Warren stops a sandbox that has no use. | |
| A user requests all resources of the cluster with many user templates. | `templates.limits` apply to each user template, also to a field with no value. `templates.maxTemplates`. The limit for the sandboxes of each user. The limit for the volumes of each user counts the volumes of user templates in each scope (policies.md, section 7.4). | A ResourceQuota for the sandbox namespace is the limit for the total. With `--max-volumes` at 0, warren has no limit for all volumes, and it writes a warning at its start. |
| A user template with an image or a setup script that never becomes ready. Each attempt of a user holds one place of that user for a maximum of `--start-timeout`. | The reaper stops such a pod: after 2 minutes for a start error, or with the reason `not_ready`. The limit for the sandboxes of each user. The count of start failures: after 2 start failures, each next start of the sandbox has a wait of 5 seconds to 5 minutes (isolation.md, section 7.3). | The count is for one sandbox. Warren has no count for each template. Thus each sandbox of a template that cannot start gets 2 attempts with no wait: for the scope `user`, each user; for the scope `chat` or `model`, each new chat ID or model ID; for the shared scope, all users together. The limits for the sandboxes of each user and for all sandboxes limit the pods. Each such attempt holds one place of that user. |
| With Kata, one sandbox fills `/dev/shm` of its node. The memory of each microVM is a file there. A full `/dev/shm` stops the other microVMs of the node, and the scheduler does not know this limit. | Each sandbox has a memory limit. | The administrator must give `/dev/shm` the size of requirement S11, and each policy with a Kata class must have a memory request that is equal to its memory limit (isolation.md, section 2.3.5). Warren cannot examine or enforce the two rules. |
| With Kata, a sandbox makes the Kata processes on the node do much work, for example `virtiofsd` for its files. | With `sandbox_cgroup_only = true`, the Kata processes are in the cgroup of the pod, and the limits of the pod plus the overhead apply to them (requirement S12). | With the value `false`, these processes have no limit. Warren cannot examine the setting. Inspection I6 examines it (isolation.md, section 2.3.9). |
| A reset schedule makes work for the Kubernetes API server with no end. Each time of a schedule gives one delete request and one create request for each volume of the policy, also for a volume with no use. | A schedule has a maximum of one time in each hour. A maximum of 4 scheduled resets operate at the same time. The volume limits. | With no retention time, this work has no end. Set a retention time together with a schedule (policies.md, section 4.3.6). |
| A user makes very many volumes, with new chats or model IDs. | Limits for the volumes of each user and for all volumes. The scopes `chat` and `model` have no volume by default, and a retention time is necessary for them. The volume limit of a user also counts the volumes of user templates in each scope. | The limit for all volumes has the default "no limit". Set `--max-volumes`, or a ResourceQuota for the sandbox namespace. |
| A client opens very many connections to warren before it authenticates. | Limits for connections with no authentication, a time limit for the authentication, and a size limit for messages. A refusal of a request with no key, or of a WebSocket before its upgrade, has a time limit of 10 seconds. Warren then closes the connection, also when the client does not send the body that it announced. | Put a rate limit before warren if clients that are not Open WebUI can connect. |
| A sandbox sends a very large or slow response. | Size limits for the tool list, time limits for writes, and no buffers for file transfers. | |
| A sandbox writes very much to its log. | | Set the log size limits of the container runtime. |
| All sandboxes use shared limits of the kernel for one user ID, for example file watches. | A policy with `userNamespace: true` gives each sandbox its own user IDs. | Without a user namespace, set the `fs.inotify` limits of the nodes for the number of sandboxes. |
| A sandbox uses all network capacity. | | Kubernetes has no standard limit. Use the functions of your network plugin. |

### 4.5 Data at rest and records

| Threat | Protection | What stays open |
|---|---|---|
| A person with access to the storage reads the files of users. | | Warren does not encrypt volumes. Use a storage class that does. |
| A person with access to the Kubernetes data reads the keys. | Each pod key is valid for one pod, and only from a pod of warren. | Turn on the encryption of Secrets in the cluster. |
| The maximum lifetime stops a sandbox with ephemeral storage during use. | | The files of the user are lost at each stop, also during use. Use persistent storage for files that a user must keep, or no maximum lifetime for such a policy (policies.md, section 7.3). |
| A wrong reset schedule deletes the files of users, also files in use. | No file goes away before the first time of a new schedule after the change. No file goes away in the delete delay after a start of warren and after a change of the policy file. A warning gives the next time of each schedule and the number of its sandboxes (policies.md, section 4.3.4). | Warren asks for no confirmation. The first time of a new schedule can come in the delete delay or immediately after it. A second warning then gives the number of due sandboxes. Read the log of warren after each change of a schedule. |
| A deleted volume keeps its data. | Warren deletes the PersistentVolumeClaim. | The storage class decides what occurs with the data. Use the reclaim policy `Delete`. |
| A user puts text into a variable or a name of a user template to change a log record, a pod specification, or an error text. | Limits for the length and the characters. The `$` escape of the pod specification. Warren does not write values of variables to its log. The error texts of the management API are fixed texts. | |
| A person with the Write permission reads the variables of each user template. | None. The read calls return the variables of the user. They do not return the variables of `defaults` and `templates.base`. | A variable of a user template is not a place for a secret ([templates.md](templates.md), section 1.2). |
| A person makes a user template and reads the variables of `defaults.env` and `templates.base.env` in its sandbox, also the locked variables. | None. Each process of a sandbox can read the variables of its pod. | A variable of `defaults` or of `templates.base` is not a place for a secret. A person with the Write permission can also open each instance of the connection and read its variables there. |
| The audit records show personal data. | Warren does not write tokens, keys, or request bodies to its log. It hides the token in the path of a browser view. | The records have user IDs, chat IDs, and paths. Protect the log. |

## 5. What warren does not protect against

- An Open WebUI server that an attacker controls. It has the connection key and can use all sandboxes.
- An administrator of the cluster or of warren who does damage.
- An error in the kernel when no runtime class is in use.
- What a user or a model does with the data in its own sandbox.
- Attacks from a sandbox on the internet, when the policy permits internet access.
- Loss of data. Warren makes no copies of volumes.
- A person with the Write permission on the connection, when user templates are on. Warren adds no mechanism against such a person. Such a person can delete each user template with the files of its users, and can run code in the sandboxes of the users of a template ([templates.md](templates.md), section 1).

## 6. Checklist for an installation

1. Put warren and the sandboxes in two namespaces. Use the sandbox namespace for nothing else.
2. Give the sandbox namespace the label `pod-security.kubernetes.io/enforce: restricted`.
3. Use a network plugin that applies network policies. Read the result of the test for each runtime class: the log of warren, the body of `/readyz`, and the metric `warren_network_test_proven` (isolation.md, section 4.4).
4. Permit connections to warren only from Open WebUI, and use TLS between them.
5. Keep the connection key in a Secret. Give it only to Open WebUI and to warren.
6. Give the service account of warren only the permissions of isolation.md, section 9, and policies.md, section 12.
7. If the cluster has public addresses, set `--egress-blocked-cidrs`.
8. Put the sandboxes on their own nodes, and use a runtime class if the users are not known persons. For Kata, obey isolation.md, section 2.3: a runtime and a RuntimeClass object only for sandboxes, and the requirements S1 to S12.
9. Set `podPidsLimit` on the nodes, and a ResourceQuota for the sandbox namespace. With a runtime class that has an overhead, the memory sum of the ResourceQuota includes that overhead for each sandbox (requirement S8). A full ResourceQuota is a start failure of a sandbox: after 2 refusals, the sandbox has a wait of a maximum of 5 minutes (isolation.md, section 7.3).
10. Use a storage class that enforces the size of a volume and deletes the data of a deleted volume.
11. Set `egress: none` for policies whose data must not leave the cluster.
12. With user templates on ([templates.md](templates.md)): set `--max-volumes` and a ResourceQuota for the sandbox namespace. Put only trusted images in `templates.allowedImages`. Give the permission for `configmaps` in the sandbox namespace only with `templates.enabled: true`. Give the Write permission on the connection only to persons who can see all sandboxes of the connection.

The Helm chart does items 1, 2, 5, and 6, and the network part of item 4 ([install.md](install.md), section 5.10).
TLS is on only when the value `tls.existingSecret` has a Secret. Item 2 applies only when the chart makes the sandbox namespace (`sandboxNamespace.create: true`).
